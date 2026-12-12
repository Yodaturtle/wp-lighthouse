<?php
/**
 * Staging copy of the site.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Builds and removes a copy of the site for trying things out: in a sub folder of the site or
 * in an empty web root of its own (a subdomain the hoster points to a folder of the same
 * webspace). The copy uses the same database with its own table prefix.
 *
 * Lighthouse drives the work in steps of a few seconds each ("staging.step"), so neither the
 * time limit of PHP nor a broken connection stops it half way; the state lives in an option.
 *
 * The copy is cut off from the live site: the connector there forgets its pairing and stays
 * switched off, scheduled tasks do not run, no mail goes out, search engines are told to stay
 * away, and only signed-in users see its pages.
 */
class LHC_Staging {

	const OPTION = 'lhc_staging';
	const MARKER = '.lighthouse-staging.json';

	/**
	 * The wp-config.php of a copy that is not finished: WordPress loads it and stops.
	 */
	const GUARD  = "<?php\n/* Lighthouse: this staging copy is not finished. */\nhttp_response_code( 503 );\nheader( 'Retry-After: 120' );\nexit;\n";
	const BUDGET = 15;   // seconds of work per step
	const ROWS   = 400;  // rows per read at most
	const READ   = 4194304; // bytes per read aimed at, from the average length of a row
	const PACKET = 900000; // bytes per insert statement
	const BIG    = 67108864; // files from this size on are copied in parts
	const PART   = 8388608;  // bytes per part of a big file
	const SPARE  = 33554432; // free space that has to remain after a file

	/**
	 * Start of the current step.
	 *
	 * @var float
	 */
	private static $started = 0.0;

	/**
	 * Search and replace pairs of the current copy: pattern => replacement.
	 *
	 * @var array
	 */
	private static $pairs = array();

	/* ------------------------------------------------------------------ state */

	/**
	 * The stored state, or null when there is no copy.
	 *
	 * @return array|null
	 */
	public static function state() {
		$state = get_option( self::OPTION, null );
		return is_array( $state ) && ! empty( $state['id'] ) ? $state : null;
	}

	/**
	 * Stores the state.
	 *
	 * @param array $state State.
	 */
	private static function save( array $state ) {
		if ( false === get_option( self::OPTION, false ) ) {
			add_option( self::OPTION, $state, '', false );
		} else {
			update_option( self::OPTION, $state, false );
		}
	}

	/**
	 * What Lighthouse shows: the copy, if there is one, and the folder of the site.
	 *
	 * @return array
	 */
	public static function info() {
		$state = self::state();
		$out   = array(
			'root'    => untrailingslashit( wp_normalize_path( ABSPATH ) ),
			'home'    => untrailingslashit( home_url() ),
			'current' => null,
		);
		if ( $state ) {
			$out['current'] = array(
				'status'   => (string) $state['status'],
				'mode'     => (string) $state['mode'],
				'url'      => (string) $state['url'],
				'dir'      => (string) $state['dir'],
				'created'  => (int) $state['created'],
				'finished' => isset( $state['finished'] ) ? (int) $state['finished'] : 0,
				'files'    => isset( $state['files'] ) ? (int) $state['files'] : 0,
				'bytes'    => isset( $state['bytes'] ) ? (int) $state['bytes'] : 0,
				'tables'   => isset( $state['tables'] ) ? count( $state['tables'] ) : 0,
				'views'    => isset( $state['views'] ) ? (int) $state['views'] : 0,
				'triggers' => isset( $state['triggers'] ) ? (int) $state['triggers'] : 0,
				'skipped'  => isset( $state['skipped'] ) ? (int) $state['skipped'] : 0,
				'error'    => isset( $state['error'] ) ? (string) $state['error'] : '',
				'by'       => isset( $state['by'] ) ? (string) $state['by'] : '',
			);
		}
		return $out;
	}

	/**
	 * The progress Lighthouse reports while it drives the steps.
	 *
	 * @param array|null $state State.
	 * @return array status (none|building|ready|deleting|failed), percent, message.
	 */
	private static function progress( $state ) {
		if ( ! $state ) {
			return array(
				'status'  => 'none',
				'percent' => 100,
				'message' => __( 'No staging copy present.', 'lighthouse-connector' ),
			);
		}
		$status  = (string) $state['status'];
		$percent = 0;
		$message = '';
		$phase   = isset( $state['phase'] ) ? $state['phase'] : '';
		$tables  = isset( $state['tables'] ) ? count( $state['tables'] ) : 0;
		if ( 'building' === $status ) {
			if ( 'db' === $phase ) {
				$percent = $tables ? (int) floor( 40 * $state['table_i'] / $tables ) : 0;
				$message = sprintf( __( 'Database: table %1$d of %2$d', 'lighthouse-connector' ), min( $state['table_i'] + 1, $tables ), $tables );
			} elseif ( 'files' === $phase ) {
				$percent = 40 + min( 55, (int) floor( $state['files'] / 400 ) );
				$message = sprintf( __( 'Files: %s copied', 'lighthouse-connector' ), number_format_i18n( $state['files'] ) );
			} else {
				$percent = 97;
				$message = __( 'Setting up the copy', 'lighthouse-connector' );
			}
		} elseif ( 'deleting' === $status ) {
			$percent = 'drop' === $phase ? 20 : 60;
			$message = 'drop' === $phase ? __( 'Deleting tables', 'lighthouse-connector' ) : __( 'Deleting files', 'lighthouse-connector' );
		} elseif ( 'ready' === $status ) {
			$percent = 100;
			$message = sprintf( __( 'Staging copy ready: %s', 'lighthouse-connector' ), $state['url'] );
			$left    = ( isset( $state['views'] ) ? (int) $state['views'] : 0 ) + ( isset( $state['triggers'] ) ? (int) $state['triggers'] : 0 );
			if ( $left ) {
				$message .= ' – ' . sprintf( __( 'not copied: %d views and triggers of the database', 'lighthouse-connector' ), $left );
			}
		} elseif ( 'failed' === $status ) {
			$message = isset( $state['error'] ) ? (string) $state['error'] : __( 'Cancelled.', 'lighthouse-connector' );
		}
		return array(
			'status'  => $status,
			'percent' => $percent,
			'message' => $message,
		);
	}

	/**
	 * Ends a step with a failure that is kept in the state.
	 *
	 * @param array  $state   State.
	 * @param string $message What went wrong.
	 * @return array
	 */
	private static function fail( array $state, $message ) {
		$state['status'] = 'failed';
		$state['error']  = $message;
		self::save( $state );
		return self::progress( $state );
	}

	/* ------------------------------------------------------------------ commands */

	/**
	 * Begins a new copy after checking the target.
	 *
	 * @param array  $args  mode (subdir|path), name for a sub folder, dir and url for a web root of its own.
	 * @param string $actor Person who started it.
	 * @return array|WP_Error
	 */
	public static function start( array $args, $actor ) {
		if ( self::state() ) {
			return new WP_Error( 'lhc_staging', __( 'A staging copy already exists. Please delete it first.', 'lighthouse-connector' ) );
		}
		if ( is_multisite() ) {
			return new WP_Error( 'lhc_staging', __( 'Multisite is not supported.', 'lighthouse-connector' ) );
		}
		$home = untrailingslashit( home_url() );
		if ( untrailingslashit( site_url() ) !== $home ) {
			return new WP_Error( 'lhc_staging', __( 'WordPress lives in its own folder beside the site address; staging copies do not support this yet.', 'lighthouse-connector' ) );
		}
		$root = untrailingslashit( wp_normalize_path( ABSPATH ) );
		$mode = isset( $args['mode'] ) ? (string) $args['mode'] : '';
		if ( 'subdir' === $mode ) {
			$name = isset( $args['name'] ) ? strtolower( trim( (string) $args['name'] ) ) : '';
			if ( ! preg_match( '/^[a-z0-9][a-z0-9\-]{0,30}$/', $name ) || in_array( $name, array( 'wp-admin', 'wp-content', 'wp-includes' ), true ) ) {
				return new WP_Error( 'lhc_staging', __( 'The name of the subfolder may only contain lowercase letters, digits and hyphens.', 'lighthouse-connector' ) );
			}
			$dir = $root . '/' . $name;
			$url = $home . '/' . $name;
			if ( file_exists( $dir ) && ( ! is_dir( $dir ) || ! self::is_empty( $dir ) ) ) {
				return new WP_Error( 'lhc_staging', sprintf( __( 'The folder “%s” already exists on the site.', 'lighthouse-connector' ), $name ) );
			}
		} elseif ( 'path' === $mode ) {
			$dir = isset( $args['dir'] ) ? untrailingslashit( wp_normalize_path( trim( (string) $args['dir'] ) ) ) : '';
			$url = isset( $args['url'] ) ? untrailingslashit( esc_url_raw( trim( (string) $args['url'] ), array( 'http', 'https' ) ) ) : '';
			if ( '' === $dir || ! path_is_absolute( $dir ) || false !== strpos( $dir, '..' ) ) {
				return new WP_Error( 'lhc_staging', __( 'Please give the folder with its full path.', 'lighthouse-connector' ) );
			}
			$real = realpath( $dir );
			if ( false === $real || ! is_dir( $real ) ) {
				return new WP_Error( 'lhc_staging', __( 'The folder does not exist. Please create it at the hosting provider first.', 'lighthouse-connector' ) );
			}
			$dir = untrailingslashit( wp_normalize_path( $real ) );
			if ( $dir === $root || 0 === strpos( $root . '/', $dir . '/' ) ) {
				return new WP_Error( 'lhc_staging', __( 'The folder contains the site itself.', 'lighthouse-connector' ) );
			}
			if ( 0 === strpos( $dir . '/', untrailingslashit( wp_normalize_path( WP_CONTENT_DIR ) ) . '/' ) ) {
				return new WP_Error( 'lhc_staging', __( 'The folder lies in wp-content of the site.', 'lighthouse-connector' ) );
			}
			if ( ! self::is_empty( $dir ) ) {
				return new WP_Error( 'lhc_staging', __( 'The folder must be empty.', 'lighthouse-connector' ) );
			}
			$parts = '' === $url ? false : wp_parse_url( $url );
			if ( ! is_array( $parts ) || empty( $parts['host'] ) || ! in_array( $parts['scheme'] ?? '', array( 'http', 'https' ), true ) || isset( $parts['query'] ) || $url === $home ) {
				return new WP_Error( 'lhc_staging', __( 'Please give a valid address for the copy.', 'lighthouse-connector' ) );
			}
		} else {
			return new WP_Error( 'lhc_staging', __( 'Unknown location for the copy.', 'lighthouse-connector' ) );
		}
		if ( ! wp_mkdir_p( $dir ) || ! is_writable( $dir ) ) {
			return new WP_Error( 'lhc_staging', __( 'The folder is not writable.', 'lighthouse-connector' ) );
		}
		$created_dir = 'subdir' === $mode;
		$check       = self::reachable( $dir, $url );
		if ( true !== $check ) {
			if ( $created_dir && self::is_empty( $dir ) ) {
				@rmdir( $dir ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- best effort.
			}
			return new WP_Error( 'lhc_staging', $check );
		}
		$id     = strtolower( wp_generate_password( 12, false, false ) );
		$tables = self::live_tables();
		$state  = array(
			'id'        => $id,
			'status'    => 'building',
			'phase'     => 'db',
			'mode'      => $mode,
			'dir'       => $dir,
			'url'       => $url,
			'prefix'    => self::new_prefix(),
			'created'   => time(),
			'by'        => sanitize_text_field( (string) $actor ),
			'tables'    => $tables['tables'],
			'views'     => $tables['views'],
			'triggers'  => self::trigger_count( $tables['tables'] ),
			'table_i'   => 0,
			'cursor'    => null,
			'created_t' => false,
			'queue'     => array( '' ),
			'pos'       => 0,
			'files'     => 0,
			'bytes'     => 0,
			'skipped'   => 0,
		);
		// The marker identifies the folder as a copy of this site; only marked folders are ever deleted.
		$marker = wp_json_encode(
			array(
				'id'      => $id,
				'site'    => $home,
				'created' => gmdate( 'c' ),
			)
		);
		if ( false === file_put_contents( $dir . '/' . self::MARKER, $marker ) ) { // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- own folder.
			return new WP_Error( 'lhc_staging', __( 'The folder is not writable.', 'lighthouse-connector' ) );
		}
		// Until the copy is set up, its folder answers with 503 instead of offering the WordPress installer.
		if ( false === file_put_contents( $dir . '/wp-config.php', self::GUARD ) ) { // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- own folder.
			return new WP_Error( 'lhc_staging', __( 'The folder is not writable.', 'lighthouse-connector' ) );
		}
		self::save( $state );
		return self::progress( $state );
	}

	/**
	 * Begins to remove the copy.
	 *
	 * @return array
	 */
	public static function delete() {
		$state = self::state();
		if ( ! $state ) {
			return self::progress( null );
		}
		$state['status'] = 'deleting';
		$state['phase']  = 'drop';
		self::save( $state );
		return self::progress( $state );
	}

	/**
	 * Does the next piece of work.
	 *
	 * @return array
	 */
	public static function step() {
		self::$started = microtime( true );
		if ( function_exists( 'set_time_limit' ) ) {
			@set_time_limit( 120 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
		}
		$state = self::state();
		if ( ! $state ) {
			return self::progress( null );
		}
		try {
			if ( 'building' === $state['status'] ) {
				return self::build( $state );
			}
			if ( 'deleting' === $state['status'] ) {
				return self::remove( $state );
			}
		} catch ( Throwable $e ) {
			return self::fail( $state, sprintf( __( 'Cancelled: %s', 'lighthouse-connector' ), $e->getMessage() ) );
		}
		return self::progress( $state );
	}

	/**
	 * Whether the current step should end.
	 *
	 * @return bool
	 */
	private static function out_of_time() {
		return microtime( true ) - self::$started > (float) apply_filters( 'lhc_staging_budget', self::BUDGET );
	}

	/* ------------------------------------------------------------------ building */

	/**
	 * Continues the copy: database, files, then the setup of the copy.
	 *
	 * @param array $state State.
	 * @return array
	 */
	private static function build( array $state ) {
		global $wpdb;
		self::$pairs = self::pairs( $state );
		if ( 'db' === $state['phase'] ) {
			// Tables arrive one by one: a row may point to a table that follows later.
			$wpdb->query( 'SET FOREIGN_KEY_CHECKS = 0' );
		}
		while ( ! self::out_of_time() ) {
			if ( 'db' === $state['phase'] ) {
				$result = self::copy_tables( $state );
			} elseif ( 'files' === $state['phase'] ) {
				$result = self::copy_files( $state );
			} elseif ( 'setup' === $state['phase'] ) {
				$result = self::setup( $state );
			} else {
				break;
			}
			if ( is_string( $result ) ) {
				return self::fail( $state, $result );
			}
			self::save( $state );
			if ( 'ready' === $state['status'] ) {
				break;
			}
		}
		self::save( $state );
		return self::progress( $state );
	}

	/**
	 * Copies the tables of the site row by row under the new prefix, with the addresses and
	 * paths of the copy.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string True, or what went wrong.
	 */
	private static function copy_tables( array &$state ) {
		global $wpdb;
		if ( $state['table_i'] >= count( $state['tables'] ) ) {
			$state['phase'] = 'files';
			return true;
		}
		$old = $state['tables'][ $state['table_i'] ];
		$new = $state['prefix'] . substr( $old, strlen( $wpdb->base_prefix ) );
		if ( empty( $state['created_t'] ) ) {
			$create = $wpdb->get_row( 'SHOW CREATE TABLE `' . esc_sql( $old ) . '`', ARRAY_N );
			if ( ! $create || empty( $create[1] ) ) {
				return sprintf( __( 'The table %s could not be read.', 'lighthouse-connector' ), $old );
			}
			$sql = self::definition_for_copy( (string) $create[1], $old, $new, $state['prefix'] );
			if ( '' === $sql ) {
				return sprintf( __( 'The table %s could not be created.', 'lighthouse-connector' ), $old );
			}
			$wpdb->query( 'DROP TABLE IF EXISTS `' . esc_sql( $new ) . '`' ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- generated name.
			if ( false === $wpdb->query( $sql ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the definition of an own table.
				return sprintf( __( 'The table %1$s could not be created: %2$s', 'lighthouse-connector' ), $new, $wpdb->last_error );
			}
			$state['created_t'] = true;
			$state['cursor']    = null;
			$state['offset']    = 0;
			$state['key']       = self::row_key( $old );
			$state['computed']  = self::computed_columns( $old );
			$state['rows']      = self::rows_per_read( $old );
		}
		$key      = isset( $state['key'] ) ? (array) $state['key'] : array();
		$computed = isset( $state['computed'] ) ? (array) $state['computed'] : array();
		$limit    = isset( $state['rows'] ) ? max( 1, (int) $state['rows'] ) : self::ROWS;
		while ( ! self::out_of_time() ) {
			if ( $key ) {
				$columns = '`' . implode( '`,`', array_map( 'esc_sql', $key ) ) . '`';
				$where   = '';
				if ( is_array( $state['cursor'] ) ) {
					// The rows after the last one copied, in the order of the key.
					$marks = implode( ',', array_fill( 0, count( $key ), '%s' ) );
					$where = $wpdb->prepare( ' WHERE (' . $columns . ') > (' . $marks . ')', array_map( 'strval', $state['cursor'] ) ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared, WordPress.DB.PreparedSQLPlaceholders.UnfinishedPrepare
				}
				$rows = $wpdb->get_results( 'SELECT * FROM `' . esc_sql( $old ) . '`' . $where . ' ORDER BY ' . $columns . ' LIMIT ' . $limit, ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			} else {
				$rows = $wpdb->get_results( 'SELECT * FROM `' . esc_sql( $old ) . '` LIMIT ' . (int) $state['offset'] . ', ' . $limit, ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			}
			if ( '' !== $wpdb->last_error ) {
				return sprintf( __( 'The table %1$s could not be read: %2$s', 'lighthouse-connector' ), $old, $wpdb->last_error );
			}
			if ( ! $rows ) {
				++$state['table_i'];
				$state['created_t'] = false;
				return true;
			}
			$values  = array();
			$size    = 0;
			$written = array();
			foreach ( $rows as $row ) {
				$row = self::row_for_copy( $old, $row, $state['prefix'] );
				if ( null === $row ) {
					continue;
				}
				// A computed column gets its value from the database.
				$row     = array_diff_key( $row, array_flip( $computed ) );
				$written = array_keys( $row );
				$parts   = array();
				foreach ( $row as $value ) {
					$parts[] = null === $value ? 'NULL' : "'" . $wpdb->_real_escape( (string) $value ) . "'";
				}
				$line     = '(' . implode( ',', $parts ) . ')';
				$values[] = $line;
				$size    += strlen( $line );
				if ( $size > self::PACKET ) {
					$error = self::insert( $new, array_keys( $row ), $values );
					if ( $error ) {
						return $error;
					}
					$values = array();
					$size   = 0;
				}
			}
			if ( $values ) {
				$error = self::insert( $new, $written, $values );
				if ( $error ) {
					return $error;
				}
			}
			$last = end( $rows );
			if ( $key ) {
				$state['cursor'] = array();
				foreach ( $key as $column ) {
					$state['cursor'][] = $last[ $column ];
				}
			} else {
				$state['offset'] += count( $rows );
			}
			if ( count( $rows ) < $limit ) {
				++$state['table_i'];
				$state['created_t'] = false;
				return true;
			}
		}
		return true;
	}

	/**
	 * Writes rows into a table of the copy.
	 *
	 * @param string   $table   Table.
	 * @param string[] $columns Columns.
	 * @param string[] $values  Rows as SQL.
	 * @return string Empty, or what went wrong.
	 */
	private static function insert( $table, array $columns, array $values ) {
		global $wpdb;
		$cols = '`' . implode( '`,`', array_map( 'esc_sql', $columns ) ) . '`';
		if ( false === $wpdb->query( 'INSERT INTO `' . esc_sql( $table ) . '` (' . $cols . ') VALUES ' . implode( ',', $values ) ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- values escaped above.
			return sprintf( __( 'Writing to %1$s failed: %2$s', 'lighthouse-connector' ), $table, $wpdb->last_error );
		}
		return '';
	}

	/**
	 * A row as the copy gets it, or null when it stays behind.
	 *
	 * @param string $table  Table of the site.
	 * @param array  $row    Row.
	 * @param string $prefix Table prefix of the copy.
	 * @return array|null
	 */
	private static function row_for_copy( $table, array $row, $prefix ) {
		global $wpdb;
		$old = $wpdb->base_prefix;
		if ( $table === $wpdb->options && isset( $row['option_name'] ) ) {
			$name = (string) $row['option_name'];
			// The pairing of the connector and this copy's own state stay on the live site.
			if ( 0 === strpos( $name, 'lhc_' ) || 0 === strpos( $name, '_transient_lhc_' ) || 0 === strpos( $name, '_transient_timeout_lhc_' ) || 0 === strpos( $name, '_site_transient_lhc_' ) ) {
				return null;
			}
			if ( $old . 'user_roles' === $name ) {
				$row['option_name'] = $prefix . 'user_roles';
			}
			if ( 'blog_public' === $name ) {
				$row['option_value'] = '0';
				return $row;
			}
		}
		if ( $table === $wpdb->usermeta && isset( $row['meta_key'] ) && 0 === strpos( (string) $row['meta_key'], $old ) ) {
			$row['meta_key'] = $prefix . substr( (string) $row['meta_key'], strlen( $old ) ); // phpcs:ignore WordPress.DB.SlowDBQuery.slow_db_query_meta_key -- not a query.
		}
		foreach ( $row as $column => $value ) {
			if ( null === $value || ( $table === $wpdb->posts && 'guid' === $column ) ) {
				continue;
			}
			$row[ $column ] = self::replace( (string) $value );
		}
		return $row;
	}

	/**
	 * The definition of a table for its copy: under the new name, with references to tables of
	 * the site pointing to their copies. Names of constraints go, as a database knows each only once.
	 *
	 * @param string $sql    CREATE TABLE of the table.
	 * @param string $old    Table of the site.
	 * @param string $new    Table of the copy.
	 * @param string $prefix Table prefix of the copy.
	 * @return string Empty if the definition is not one of a table.
	 */
	public static function definition_for_copy( $sql, $old, $new, $prefix ) {
		global $wpdb;
		$sql = preg_replace( '/^CREATE TABLE `' . preg_quote( $old, '/' ) . '`/', 'CREATE TABLE `' . $new . '`', $sql, 1, $count );
		if ( ! $count ) {
			return '';
		}
		$sql = preg_replace( '/CONSTRAINT `[^`]+` (FOREIGN KEY|CHECK)\b/', '$1', $sql );
		return (string) preg_replace( '/\bREFERENCES `' . preg_quote( $wpdb->base_prefix, '/' ) . '([^`]+)`/', 'REFERENCES `' . $prefix . '$1`', $sql );
	}

	/**
	 * The columns that order the rows of a table without gaps: its primary key, otherwise a
	 * unique key without empty values. Without one the rows are read by their position.
	 *
	 * @param string $table Table.
	 * @return string[]
	 */
	public static function row_key( $table ) {
		global $wpdb;
		$keys = $wpdb->get_results( 'SHOW KEYS FROM `' . esc_sql( $table ) . '`', ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		$sets = array();
		foreach ( (array) $keys as $key ) {
			if ( ! isset( $key['Key_name'], $key['Column_name'] ) || ! isset( $key['Non_unique'] ) || 0 !== (int) $key['Non_unique'] ) {
				continue;
			}
			$name = (string) $key['Key_name'];
			if ( ! isset( $sets[ $name ] ) ) {
				$sets[ $name ] = array(
					'columns' => array(),
					'usable'  => true,
				);
			}
			// A key over the start of a text only, or with empty values, does not tell rows apart.
			if ( ! empty( $key['Sub_part'] ) || ( isset( $key['Null'] ) && 'YES' === $key['Null'] ) ) {
				$sets[ $name ]['usable'] = false;
			}
			$sets[ $name ]['columns'][ (int) $key['Seq_in_index'] ] = (string) $key['Column_name'];
		}
		if ( isset( $sets['PRIMARY'] ) ) {
			$sets = array( 'PRIMARY' => $sets['PRIMARY'] ) + $sets;
		}
		foreach ( $sets as $set ) {
			if ( $set['usable'] && $set['columns'] ) {
				ksort( $set['columns'] );
				return array_values( $set['columns'] );
			}
		}
		return array();
	}

	/**
	 * The columns of a table the database computes itself.
	 *
	 * @param string $table Table.
	 * @return string[]
	 */
	public static function computed_columns( $table ) {
		global $wpdb;
		$out = array();
		foreach ( (array) $wpdb->get_results( 'SHOW COLUMNS FROM `' . esc_sql( $table ) . '`', ARRAY_A ) as $column ) { // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
			if ( isset( $column['Field'], $column['Extra'] ) && preg_match( '/\b(GENERATED|VIRTUAL|PERSISTENT|STORED)\b/i', (string) $column['Extra'] ) && false === stripos( (string) $column['Extra'], 'DEFAULT_GENERATED' ) ) {
				$out[] = (string) $column['Field'];
			}
		}
		return $out;
	}

	/**
	 * How many rows of a table one read takes: fewer where the rows are large.
	 *
	 * @param string $table Table.
	 * @return int
	 */
	public static function rows_per_read( $table ) {
		global $wpdb;
		$status  = $wpdb->get_row( $wpdb->prepare( 'SHOW TABLE STATUS LIKE %s', $wpdb->esc_like( $table ) ), ARRAY_A );
		$average = is_array( $status ) && ! empty( $status['Avg_row_length'] ) ? (int) $status['Avg_row_length'] : 0;
		return $average > 0 ? max( 5, min( self::ROWS, (int) floor( self::READ / $average ) ) ) : self::ROWS;
	}

	/**
	 * The tables of the site, and how many views there are beside them. Views are not copied.
	 *
	 * @return array tables (string[]), views (int).
	 */
	public static function live_tables() {
		global $wpdb;
		$like = $wpdb->esc_like( $wpdb->base_prefix ) . '%';
		$full = $wpdb->get_results( $wpdb->prepare( 'SHOW FULL TABLES LIKE %s', $like ), ARRAY_N );
		if ( $full && isset( $full[0][1] ) ) {
			$tables = array();
			$views  = 0;
			foreach ( $full as $row ) {
				if ( 'BASE TABLE' === strtoupper( (string) $row[1] ) ) {
					$tables[] = (string) $row[0];
				} else {
					++$views;
				}
			}
			return array(
				'tables' => $tables,
				'views'  => $views,
			);
		}
		$tables = $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $like ) );
		return array(
			'tables' => array_values( array_filter( (array) $tables, 'is_string' ) ),
			'views'  => 0,
		);
	}

	/**
	 * How many triggers hang on tables of the site. Triggers are not copied.
	 *
	 * @param string[] $tables Tables of the site.
	 * @return int
	 */
	private static function trigger_count( array $tables ) {
		global $wpdb;
		$count = 0;
		foreach ( (array) $wpdb->get_results( 'SHOW TRIGGERS', ARRAY_A ) as $trigger ) {
			if ( isset( $trigger['Table'] ) && in_array( (string) $trigger['Table'], $tables, true ) ) {
				++$count;
			}
		}
		return $count;
	}

	/**
	 * A table prefix no table uses yet, unrelated to the prefix of the site.
	 *
	 * @return string
	 */
	private static function new_prefix() {
		global $wpdb;
		for ( $i = 0; $i < 20; $i++ ) {
			$prefix = 'lhs' . strtolower( wp_generate_password( 4, false, false ) ) . '_';
			if ( 0 === strpos( $prefix, $wpdb->base_prefix ) || 0 === strpos( $wpdb->base_prefix, $prefix ) ) {
				continue;
			}
			if ( ! $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $prefix ) . '%' ) ) ) {
				return $prefix;
			}
		}
		return 'lhs' . time() . '_';
	}

	/**
	 * Copies the files of the site, folder by folder. Caches, backups and other copies stay behind.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string
	 */
	private static function copy_files( array &$state ) {
		$root = untrailingslashit( wp_normalize_path( ABSPATH ) );
		$dest = $state['dir'];
		while ( ! self::out_of_time() ) {
			if ( ! $state['queue'] ) {
				$state['phase'] = 'setup';
				return true;
			}
			$rel     = $state['queue'][0];
			$source  = '' === $rel ? $root : $root . '/' . $rel;
			$entries = is_dir( $source ) ? scandir( $source ) : array();
			if ( false === $entries ) {
				$entries = array();
			}
			$entries = array_values( array_diff( $entries, array( '.', '..' ) ) );
			$target  = '' === $rel ? $dest : $dest . '/' . $rel;
			if ( ! is_dir( $target ) && ! wp_mkdir_p( $target ) ) {
				return sprintf( __( 'The folder %s could not be created in the copy.', 'lighthouse-connector' ), $rel );
			}
			for ( $i = $state['pos'], $n = count( $entries ); $i < $n; $i++ ) {
				if ( self::out_of_time() ) {
					$state['pos'] = $i;
					return true;
				}
				$name = $entries[ $i ];
				$path = $source . '/' . $name;
				$sub  = '' === $rel ? $name : $rel . '/' . $name;
				if ( self::left_out( $sub, $path, $state ) ) {
					continue;
				}
				if ( is_link( $path ) ) {
					++$state['skipped'];
					continue;
				}
				if ( is_dir( $path ) ) {
					$state['queue'][] = $sub;
					continue;
				}
				$to   = $dest . '/' . $sub;
				$size = (int) @filesize( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- unreadable files are skipped.
				if ( file_exists( $to ) && (int) filesize( $to ) === $size ) {
					continue; // Copied in an earlier, interrupted step.
				}
				$free = function_exists( 'disk_free_space' ) ? @disk_free_space( $dest ) : false; // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
				if ( false !== $free && $free < $size + self::SPARE ) {
					return sprintf( __( 'Not enough free space for the copy: %1$s is free, the file %2$s needs %3$s.', 'lighthouse-connector' ), size_format( $free ), $sub, size_format( $size ) );
				}
				if ( $size >= (int) apply_filters( 'lhc_staging_big_file', self::BIG ) ) {
					$done = self::copy_in_parts( $path, $to, $size, $state );
					if ( is_string( $done ) ) {
						return $done;
					}
					if ( ! $done ) {
						$state['pos'] = $i; // Continued with the next step.
						return true;
					}
					++$state['files'];
					$state['bytes'] += $size;
					continue;
				}
				if ( ! @copy( $path, $to ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- reported below.
					if ( ! is_readable( $path ) ) {
						++$state['skipped'];
						continue;
					}
					return sprintf( __( 'The file %s could not be copied. Is there enough free space?', 'lighthouse-connector' ), $sub );
				}
				++$state['files'];
				$state['bytes'] += $size;
			}
			array_shift( $state['queue'] );
			$state['pos'] = 0;
		}
		return true;
	}

	/**
	 * Copies a big file part by part, over several steps if need be. The parts go into a file
	 * beside the target that takes its name once it is complete.
	 *
	 * @param string $from  File of the site.
	 * @param string $to    File of the copy.
	 * @param int    $size  Size of the file.
	 * @param array  $state State, changed in place.
	 * @return bool|string True when the file is complete, false when time ran out, or what went wrong.
	 */
	private static function copy_in_parts( $from, $to, $size, array &$state ) {
		$tmp  = $to . '.lhpart';
		$done = isset( $state['part'] ) && $state['part']['file'] === $to && is_file( $tmp ) && (int) filesize( $tmp ) === (int) $state['part']['done'] ? (int) $state['part']['done'] : 0;
		$in   = @fopen( $from, 'rb' ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.file_system_operations_fopen -- a stream is needed to copy in parts.
		if ( ! $in ) {
			++$state['skipped'];
			return true;
		}
		$out = @fopen( $tmp, $done ? 'ab' : 'wb' ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.file_system_operations_fopen -- as above.
		if ( ! $out ) {
			fclose( $in ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
			return sprintf( __( 'The file %s could not be copied. Is there enough free space?', 'lighthouse-connector' ), basename( $to ) );
		}
		$part = max( 65536, (int) apply_filters( 'lhc_staging_part', self::PART ) );
		fseek( $in, $done );
		while ( $done < $size && ! self::out_of_time() ) {
			$copied = stream_copy_to_stream( $in, $out, min( $part, $size - $done ) );
			if ( false === $copied || 0 === $copied ) {
				fclose( $in ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
				fclose( $out ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
				return sprintf( __( 'The file %s could not be copied. Is there enough free space?', 'lighthouse-connector' ), basename( $to ) );
			}
			$done += $copied;
		}
		fclose( $in ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
		fclose( $out ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
		if ( $done < $size ) {
			$state['part'] = array(
				'file' => $to,
				'done' => $done,
			);
			return false;
		}
		unset( $state['part'] );
		if ( ! @rename( $tmp, $to ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.rename_rename -- reported here.
			return sprintf( __( 'The file %s could not be copied. Is there enough free space?', 'lighthouse-connector' ), basename( $to ) );
		}
		return true;
	}

	/**
	 * Whether a file or folder of the site stays out of the copy.
	 *
	 * @param string $rel   Path relative to the site.
	 * @param string $path  Full path.
	 * @param array  $state State.
	 * @return bool
	 */
	private static function left_out( $rel, $path, array $state ) {
		if ( wp_normalize_path( $path ) === $state['dir'] ) {
			return true;
		}
		static $names = array(
			'wp-config.php',
			'.git',
			'.svn',
			'wp-content/cache',
			'wp-content/upgrade',
			'wp-content/upgrade-temp-backup',
			'wp-content/updraft',
			'wp-content/ai1wm-backups',
			'wp-content/backups-dup-lite',
			'wp-content/backups-dup-pro',
			'wp-content/advanced-cache.php',
			'wp-content/object-cache.php',
			'wp-content/debug.log',
		);
		if ( in_array( $rel, $names, true ) ) {
			return true;
		}
		if ( preg_match( '#^wp-content/(uploads/)?(backwpup-|wpvivid)#', $rel ) ) {
			return true;
		}
		// Other copies, also of other sites.
		return is_dir( $path ) && file_exists( $path . '/' . self::MARKER );
	}

	/**
	 * Sets the copy up: configuration, address rules and the protection of the copy.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string
	 */
	private static function setup( array &$state ) {
		$dir    = $state['dir'];
		$source = file_exists( ABSPATH . 'wp-config.php' ) ? ABSPATH . 'wp-config.php' : dirname( ABSPATH ) . '/wp-config.php';
		$config = is_readable( $source ) ? (string) file_get_contents( $source ) : ''; // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		if ( '' === $config ) {
			return __( 'The wp-config.php of the site could not be read.', 'lighthouse-connector' );
		}
		// The prefix may be a literal or an expression, as in the wp-config.php of container images.
		$config = preg_replace( '/\$table_prefix\s*=\s*[^;]+;/', '$table_prefix = \'' . $state['prefix'] . '\';', $config, 1, $count );
		if ( ! $count ) {
			// No assignment to replace: the copy gets its own right before WordPress starts.
			$config = preg_replace( '/^[ \t]*require_once\s*\(?\s*ABSPATH\s*\.\s*[\'"]wp-settings\.php[\'"]/m', '$table_prefix = \'' . $state['prefix'] . '\';' . "\n$0", $config, 1, $count );
		}
		if ( ! $count ) {
			return __( 'The table prefix is missing in wp-config.php.', 'lighthouse-connector' );
		}
		$own = array( 'WP_HOME', 'WP_SITEURL', 'WP_ENVIRONMENT_TYPE', 'DISABLE_WP_CRON', 'LIGHTHOUSE_CONNECTOR_DISABLED', 'WP_CACHE' );
		foreach ( $own as $name ) {
			// Neutralised rather than removed: a condition in front of it stays valid PHP.
			$config = preg_replace( '/\bdefine\s*\(\s*[\'"]' . $name . '[\'"]\s*,[^;]*\)\s*;/', 'null;', $config );
		}
		$config = self::replace( $config );
		$url    = var_export( $state['url'], true ); // phpcs:ignore WordPress.PHP.DevelopmentFunctions.error_log_var_export -- writes a PHP literal.
		$block  = '/* Lighthouse: staging copy of ' . untrailingslashit( home_url() ) . " */\n"
			. "defined( 'WP_HOME' ) || define( 'WP_HOME', " . $url . " );\n"
			. "defined( 'WP_SITEURL' ) || define( 'WP_SITEURL', " . $url . " );\n"
			. "defined( 'WP_ENVIRONMENT_TYPE' ) || define( 'WP_ENVIRONMENT_TYPE', 'staging' );\n"
			. "defined( 'DISABLE_WP_CRON' ) || define( 'DISABLE_WP_CRON', true );\n"
			. "defined( 'WP_CACHE' ) || define( 'WP_CACHE', false );\n"
			. "defined( 'LIGHTHOUSE_CONNECTOR_DISABLED' ) || define( 'LIGHTHOUSE_CONNECTOR_DISABLED', true );\n";
		$config = preg_replace( '/^<\?php\s*/', "<?php\n" . $block . "\n", $config, 1, $count );
		if ( ! $count ) {
			return __( 'The wp-config.php of the site has an unexpected format.', 'lighthouse-connector' );
		}
		if ( false === file_put_contents( $dir . '/wp-config.php', $config ) ) { // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- the configuration of the copy.
			return __( 'The wp-config.php of the copy could not be written.', 'lighthouse-connector' );
		}
		// Address rules of the copy: a copy in a sub folder has its own base.
		$htaccess = $dir . '/.htaccess';
		if ( is_file( $htaccess ) ) {
			$live  = trailingslashit( (string) wp_parse_url( home_url( '/' ), PHP_URL_PATH ) );
			$base  = trailingslashit( (string) wp_parse_url( $state['url'] . '/', PHP_URL_PATH ) );
			$rules = (string) file_get_contents( $htaccess ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
			if ( $live !== $base ) {
				$rules = str_replace(
					array( 'RewriteBase ' . $live . "\n", 'RewriteRule . ' . $live . 'index.php' ),
					array( 'RewriteBase ' . $base . "\n", 'RewriteRule . ' . $base . 'index.php' ),
					$rules
				);
				file_put_contents( $htaccess, $rules ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- the rules of the copy.
			}
		}
		$mu = $dir . '/wp-content/mu-plugins';
		if ( ! wp_mkdir_p( $mu ) ) {
			return __( 'The protection of the copy could not be set up.', 'lighthouse-connector' );
		}
		file_put_contents( $mu . '/lighthouse-staging.php', self::guard_plugin() ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- protection of the copy.
		$state['status']   = 'ready';
		$state['phase']    = 'done';
		$state['finished'] = time();
		unset( $state['queue'], $state['cursor'], $state['offset'], $state['key'], $state['computed'], $state['rows'], $state['part'] );
		return true;
	}

	/**
	 * The must-use plugin that keeps the copy to itself.
	 *
	 * @return string
	 */
	private static function guard_plugin() {
		return <<<'PHP'
<?php
/**
 * Plugin Name: Lighthouse Staging
 * Description: This site is a staging copy. Only signed-in users see it, no e-mails leave it, and search engines stay out.
 */

defined( 'ABSPATH' ) || exit;

add_filter( 'pre_wp_mail', '__return_false' );
add_filter( 'pre_option_blog_public', function () {
	return '0';
} );
add_action( 'template_redirect', function () {
	if ( ! is_user_logged_in() ) {
		auth_redirect();
	}
}, 0 );
add_action( 'admin_bar_menu', function ( $bar ) {
	$bar->add_node( array( 'id' => 'lighthouse-staging', 'title' => 'Staging', 'meta' => array( 'title' => __( 'Staging copy', 'lighthouse-connector' ) ) ) );
}, 1 );
PHP;
	}

	/* ------------------------------------------------------------------ removing */

	/**
	 * Removes the tables and then the files of the copy.
	 *
	 * @param array $state State.
	 * @return array
	 */
	private static function remove( array $state ) {
		global $wpdb;
		if ( 'drop' === $state['phase'] ) {
			$prefix = (string) $state['prefix'];
			if ( ! preg_match( '/^lhs[a-z0-9]+_$/', $prefix ) ) {
				return self::fail( $state, __( 'Unexpected table prefix of the copy; nothing deleted.', 'lighthouse-connector' ) );
			}
			$tables = (array) $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $prefix ) . '%' ) );
			// The tables of the copy may point to each other; the order of deleting must not matter.
			$wpdb->query( 'SET FOREIGN_KEY_CHECKS = 0' );
			foreach ( $tables as $table ) {
				if ( self::out_of_time() ) {
					return self::progress( $state );
				}
				$wpdb->query( 'DROP TABLE IF EXISTS `' . esc_sql( $table ) . '`' ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- generated name.
			}
			$state['phase'] = 'files';
			self::save( $state );
		}
		$dir = (string) $state['dir'];
		if ( is_dir( $dir ) ) {
			$marker = $dir . '/' . self::MARKER;
			$mark   = is_file( $marker ) ? json_decode( (string) file_get_contents( $marker ), true ) : null; // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- own file.
			if ( ! is_array( $mark ) || ! isset( $mark['id'] ) || $mark['id'] !== $state['id'] ) {
				delete_option( self::OPTION );
				return array(
					'status'  => 'none',
					'percent' => 100,
					'message' => __( 'Tables deleted. The folder carries no mark of this copy and stays in place.', 'lighthouse-connector' ),
				);
			}
			$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $dir, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::CHILD_FIRST );
			foreach ( $items as $item ) {
				$path = $item->getPathname();
				if ( wp_normalize_path( $path ) === wp_normalize_path( $marker ) ) {
					continue; // Last of all: until then the folder stays recognisable.
				}
				if ( self::out_of_time() ) {
					return self::progress( $state );
				}
				if ( $item->isDir() && ! $item->isLink() ) {
					@rmdir( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
				} else {
					@unlink( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
				}
			}
			@unlink( $marker ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
			if ( 'subdir' === $state['mode'] ) {
				@rmdir( $dir ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
			}
		}
		delete_option( self::OPTION );
		return self::progress( null );
	}

	/* ------------------------------------------------------------------ helpers */

	/**
	 * Whether a folder holds nothing.
	 *
	 * @param string $dir Folder.
	 * @return bool
	 */
	private static function is_empty( $dir ) {
		$entries = @scandir( $dir ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
		return is_array( $entries ) && ! array_diff( $entries, array( '.', '..' ) );
	}

	/**
	 * Whether the address serves the folder: a file with a random content is written there and
	 * fetched over the address.
	 *
	 * @param string $dir Folder.
	 * @param string $url Address.
	 * @return true|string
	 */
	private static function reachable( $dir, $url ) {
		$name  = 'lighthouse-staging-check-' . strtolower( wp_generate_password( 8, false, false ) ) . '.txt';
		$token = wp_generate_password( 24, false, false );
		if ( false === file_put_contents( $dir . '/' . $name, $token ) ) { // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- short check.
			return __( 'The folder is not writable.', 'lighthouse-connector' );
		}
		$res = wp_remote_get(
			$url . '/' . $name,
			array(
				'timeout'     => 15,
				'redirection' => 2,
				'sslverify'   => false, // Only whether the folder is served there is checked, before a certificate may exist.
			)
		);
		wp_delete_file( $dir . '/' . $name );
		if ( is_wp_error( $res ) ) {
			return sprintf( __( 'The address is not reachable: %s', 'lighthouse-connector' ), $res->get_error_message() );
		}
		if ( 200 !== (int) wp_remote_retrieve_response_code( $res ) || trim( (string) wp_remote_retrieve_body( $res ) ) !== $token ) {
			return __( 'This folder cannot be seen at the address.', 'lighthouse-connector' );
		}
		return true;
	}

	/**
	 * Search and replace pairs for a copy: the address of the site in the forms it is stored in
	 * (both schemes, with and without "www.", escaped as in JSON, encoded as in a query, without a
	 * scheme) and the folder of the site. A match must not continue the name: a host "example.de"
	 * leaves "example.dev" alone.
	 *
	 * @param array $state State.
	 * @return array pattern => replacement
	 */
	private static function pairs( array $state ) {
		return self::pairs_between( home_url(), untrailingslashit( wp_normalize_path( ABSPATH ) ), $state['url'], $state['dir'] );
	}

	/**
	 * The replacements that move addresses and paths from one place of a site to another.
	 *
	 * @param string $from_home Address of the site the data comes from.
	 * @param string $from_root WordPress folder the data comes from.
	 * @param string $to        Address of the site the data goes to, without trailing slash.
	 * @param string $to_dir    WordPress folder the data goes to, without trailing slash.
	 * @return array Patterns and their replacements.
	 */
	public static function pairs_between( $from_home, $from_root, $to, $to_dir ) {
		$home    = untrailingslashit( (string) $from_home );
		$bare    = (string) preg_replace( '#^https?://#', '', $home );
		$to      = untrailingslashit( (string) $to );
		$to_bare = (string) preg_replace( '#^https?://#', '', $to );
		$end     = '(?![A-Za-z0-9\-]|\.[A-Za-z0-9])';
		$json    = function ( $text ) {
			return str_replace( '/', '\/', $text );
		};
		$names   = array( $bare, 0 === stripos( $bare, 'www.' ) ? substr( $bare, 4 ) : 'www.' . $bare );
		$pairs   = array();
		foreach ( $names as $name ) {
			foreach ( array( 'https://' . $name, 'http://' . $name ) as $from ) {
				$pairs[ '#' . preg_quote( $from, '#' ) . $end . '#' ]                             = $to;
				$pairs[ '#' . preg_quote( $json( $from ), '#' ) . $end . '#' ]                    = $json( $to );
				$pairs[ '#' . preg_quote( rawurlencode( $from ), '#' ) . '(?![A-Za-z0-9\-.])#i' ] = rawurlencode( $to );
			}
		}
		foreach ( $names as $name ) {
			// Without a scheme: "//host/…", but not the end of "https://host/…".
			$pairs[ '#(?<![:A-Za-z0-9])' . preg_quote( '//' . $name, '#' ) . $end . '#' ]              = '//' . $to_bare;
			$pairs[ '#(?<![:A-Za-z0-9\\\\])' . preg_quote( $json( '//' . $name ), '#' ) . $end . '#' ] = $json( '//' . $to_bare );
		}
		$root = untrailingslashit( (string) $from_root );
		if ( strlen( $root ) > 1 && $root !== untrailingslashit( (string) $to_dir ) ) {
			$pairs[ '#' . preg_quote( $root, '#' ) . '(?![A-Za-z0-9_\-])#' ]          = $to_dir;
			$pairs[ '#' . preg_quote( $json( $root ), '#' ) . '(?![A-Za-z0-9_\-])#' ] = $json( $to_dir );
		}
		return $pairs;
	}

	/**
	 * Uses given replacements for replace(); for data brought in from another place.
	 *
	 * @param array $pairs Patterns and replacements from pairs_between().
	 */
	public static function use_custom_pairs( array $pairs ) {
		self::$pairs = $pairs;
	}

	/**
	 * Replaces addresses and paths in a value; serialized data keeps valid lengths.
	 *
	 * @param string $value Value.
	 * @param int    $depth Nesting of serialized strings.
	 * @return string
	 */
	public static function replace( $value, $depth = 0 ) {
		if ( '' === $value || ! self::$pairs ) {
			return $value;
		}
		if ( $depth < 8 && is_serialized( $value ) ) {
			$pos = 0;
			$out = self::walk( $value, $pos, $depth, 0 );
			if ( false !== $out && strlen( $value ) === $pos ) {
				return $out;
			}
			return $value; // Not readable: left as it is rather than broken.
		}
		$out = preg_replace( array_keys( self::$pairs ), array_values( self::$pairs ), $value );
		return null === $out ? $value : $out;
	}

	/**
	 * Uses the pairs of a copy for replace(); for tests of the replacement.
	 *
	 * @param array $state At least url and dir.
	 */
	public static function use_pairs( array $state ) {
		self::$pairs = self::pairs( $state );
	}

	/**
	 * Rebuilds one serialized value with replaced strings, without creating any object.
	 *
	 * @param string $s     Serialized data.
	 * @param int    $i     Position, moved past the value.
	 * @param int    $depth Nesting of serialized strings.
	 * @param int    $level Nesting of arrays and objects.
	 * @return string|false
	 */
	private static function walk( $s, &$i, $depth, $level ) {
		if ( $level > 64 || ! isset( $s[ $i ] ) ) {
			return false;
		}
		$type = $s[ $i ];
		switch ( $type ) {
			case 'N':
				if ( 'N;' !== substr( $s, $i, 2 ) ) {
					return false;
				}
				$i += 2;
				return 'N;';
			case 'b':
			case 'i':
			case 'd':
			case 'r':
			case 'R':
				$end = strpos( $s, ';', $i );
				if ( false === $end ) {
					return false;
				}
				$out = substr( $s, $i, $end - $i + 1 );
				$i   = $end + 1;
				return $out;
			case 's':
				if ( ! preg_match( '/\Gs:(\d+):"/', $s, $m, 0, $i ) ) {
					return false;
				}
				$start = $i + strlen( $m[0] );
				$len   = (int) $m[1];
				if ( substr( $s, $start + $len, 2 ) !== '";' ) {
					return false;
				}
				$str = self::replace( substr( $s, $start, $len ), $depth + 1 );
				$i   = $start + $len + 2;
				return 's:' . strlen( $str ) . ':"' . $str . '";';
			case 'a':
				if ( ! preg_match( '/\Ga:(\d+):\{/', $s, $m, 0, $i ) ) {
					return false;
				}
				$i  += strlen( $m[0] );
				$out = $m[0];
				for ( $n = 0; $n < 2 * (int) $m[1]; $n++ ) {
					$part = self::walk( $s, $i, $depth, $level + 1 );
					if ( false === $part ) {
						return false;
					}
					$out .= $part;
				}
				if ( ! isset( $s[ $i ] ) || '}' !== $s[ $i ] ) {
					return false;
				}
				++$i;
				return $out . '}';
			case 'O':
				if ( ! preg_match( '/\GO:(\d+):"/', $s, $m, 0, $i ) ) {
					return false;
				}
				$name_end = $i + strlen( $m[0] ) + (int) $m[1];
				if ( ! preg_match( '/\G":(\d+):\{/', $s, $c, 0, $name_end ) ) {
					return false;
				}
				$out = substr( $s, $i, $name_end - $i ) . $c[0];
				$i   = $name_end + strlen( $c[0] );
				for ( $n = 0; $n < 2 * (int) $c[1]; $n++ ) {
					$part = self::walk( $s, $i, $depth, $level + 1 );
					if ( false === $part ) {
						return false;
					}
					$out .= $part;
				}
				if ( ! isset( $s[ $i ] ) || '}' !== $s[ $i ] ) {
					return false;
				}
				++$i;
				return $out . '}';
			case 'C':
				// Custom serialization: the data is opaque and copied unchanged.
				if ( ! preg_match( '/\GC:(\d+):"/', $s, $m, 0, $i ) ) {
					return false;
				}
				$name_end = $i + strlen( $m[0] ) + (int) $m[1];
				if ( ! preg_match( '/\G":(\d+):\{/', $s, $c, 0, $name_end ) ) {
					return false;
				}
				$end = $name_end + strlen( $c[0] ) + (int) $c[1];
				if ( ! isset( $s[ $end ] ) || '}' !== $s[ $end ] ) {
					return false;
				}
				$out = substr( $s, $i, $end - $i + 1 );
				$i   = $end + 1;
				return $out;
			case 'E':
				if ( ! preg_match( '/\GE:(\d+):"/', $s, $m, 0, $i ) ) {
					return false;
				}
				$end = $i + strlen( $m[0] ) + (int) $m[1];
				if ( substr( $s, $end, 2 ) !== '";' ) {
					return false;
				}
				$out = substr( $s, $i, $end - $i + 2 );
				$i   = $end + 2;
				return $out;
		}
		return false;
	}
}
