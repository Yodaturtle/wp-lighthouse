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
				'status'          => (string) $state['status'],
				'mode'            => (string) $state['mode'],
				'url'             => (string) $state['url'],
				'dir'             => (string) $state['dir'],
				'created'         => (int) $state['created'],
				'finished'        => isset( $state['finished'] ) ? (int) $state['finished'] : 0,
				'files'           => isset( $state['files'] ) ? (int) $state['files'] : 0,
				'bytes'           => isset( $state['bytes'] ) ? (int) $state['bytes'] : 0,
				'tables'          => isset( $state['tables'] ) ? count( $state['tables'] ) : 0,
				'views'           => isset( $state['views'] ) ? (int) $state['views'] : 0,
				'triggers'        => isset( $state['triggers'] ) ? (int) $state['triggers'] : 0,
				'skipped'         => isset( $state['skipped'] ) ? (int) $state['skipped'] : 0,
				'error'           => isset( $state['error'] ) ? (string) $state['error'] : '',
				'by'              => isset( $state['by'] ) ? (string) $state['by'] : '',
				'published'       => isset( $state['published'] ) ? (int) $state['published'] : 0,
				'published_scope' => isset( $state['published_scope'] ) ? (string) $state['published_scope'] : '',
				'publish_error'   => isset( $state['publish_error'] ) ? (string) $state['publish_error'] : '',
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
		} elseif ( 'publishing' === $status ) {
			$copied  = isset( $state['p_files'] ) ? (int) $state['p_files'] : 0;
			$percent = 'pfiles' === $phase ? min( 45, (int) floor( $copied / 200 ) ) : 50;
			/* translators: %s: number of files */
			$message = sprintf( __( 'Files: %s transferred', 'lighthouse-connector' ), number_format_i18n( $copied ) );
			if ( 'pprune' === $phase ) {
				$percent = 50;
				$message = __( 'Removing files the copy no longer has', 'lighthouse-connector' );
			} elseif ( 'pdb' === $phase ) {
				$count   = isset( $state['p_tables'] ) ? count( $state['p_tables'] ) : 0;
				$percent = 55 + ( $count ? (int) floor( 35 * $state['p_i'] / $count ) : 0 );
				/* translators: 1: number of the table, 2: number of tables */
				$message = sprintf( __( 'Database: table %1$d of %2$d', 'lighthouse-connector' ), min( $state['p_i'] + 1, $count ), $count );
			} elseif ( 'pswap' === $phase || 'pclean' === $phase ) {
				$percent = 95;
				$message = __( 'Switching the database of the site', 'lighthouse-connector' );
			}
		} elseif ( 'deleting' === $status ) {
			$percent = 'drop' === $phase ? 20 : 60;
			$message = 'drop' === $phase ? __( 'Deleting tables', 'lighthouse-connector' ) : __( 'Deleting files', 'lighthouse-connector' );
		} elseif ( 'ready' === $status && ! empty( $state['published_now'] ) ) {
			$percent = 100;
			$message = 'all' === $state['published_scope']
				? __( 'The copy was transferred to the site: files and database.', 'lighthouse-connector' ) . ( empty( $state['p_lost'] ) ? '' : ' ' . sprintf( /* translators: %d: number of triggers */ __( 'Triggers of the database not kept: %d', 'lighthouse-connector' ), (int) $state['p_lost'] ) )
				/* translators: %s: number of files */
				: sprintf( __( 'The files of the copy were transferred to the site: %s files.', 'lighthouse-connector' ), number_format_i18n( isset( $state['p_files'] ) ? (int) $state['p_files'] : 0 ) );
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
			if ( 'publishing' === $state['status'] ) {
				return self::publish_step( $state );
			}
		} catch ( Throwable $e ) {
			if ( 'publishing' === $state['status'] ) {
				/* translators: %s: error */
				return self::publish_fail( $state, sprintf( __( 'Cancelled: %s', 'lighthouse-connector' ), $e->getMessage() ) );
			}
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
add_filter( 'rest_authentication_errors', function ( $result ) {
	if ( is_wp_error( $result ) || is_user_logged_in() ) {
		return $result;
	}
	return new WP_Error( 'rest_not_logged_in', 'Staging', array( 'status' => 401 ) );
}, 99 );
add_filter( 'xmlrpc_enabled', '__return_false' );
add_action( 'admin_bar_menu', function ( $bar ) {
	$bar->add_node( array( 'id' => 'lighthouse-staging', 'title' => 'Staging', 'meta' => array( 'title' => __( 'Staging copy', 'lighthouse-connector' ) ) ) );
}, 1 );
PHP;
	}

	/* ------------------------------------------------------------------ transferring */

	/**
	 * The folders of wp-content whose files the copy transfers to the site.
	 */
	const PUBLISH_DIRS = array( 'plugins', 'themes', 'mu-plugins', 'uploads', 'languages' );

	/**
	 * The folders in which files the copy deleted are deleted on the site as well.
	 */
	const PRUNE_DIRS = array( 'plugins', 'themes', 'mu-plugins' );

	/**
	 * Begins to transfer the copy to the site: its files, or its files and its database.
	 *
	 * The finish time of the copy is the common starting point: a file of the copy changed after it
	 * replaces the one of the site, a file of the site changed after it stays, and a file of the
	 * site older than it that the copy no longer has is deleted. With the database, the tables of
	 * the copy are rebuilt for the site and then take the place of its tables in one switch; the
	 * tables of the connector and its settings stay those of the site.
	 *
	 * @param array $args scope (files|all).
	 * @return array|WP_Error
	 */
	public static function publish( array $args ) {
		$state = self::state();
		if ( ! $state || 'ready' !== $state['status'] ) {
			return new WP_Error( 'lhc_staging', __( 'There is no finished staging copy.', 'lighthouse-connector' ) );
		}
		$scope = isset( $args['scope'] ) ? (string) $args['scope'] : '';
		if ( ! in_array( $scope, array( 'files', 'all' ), true ) ) {
			return new WP_Error( 'lhc_staging', __( 'Unknown scope of the transfer.', 'lighthouse-connector' ) );
		}
		$check = self::copy_intact( $state, 'all' === $scope );
		if ( true !== $check ) {
			return new WP_Error( 'lhc_staging', $check );
		}
		$state['status']    = 'publishing';
		$state['phase']     = 'pfiles';
		$state['p_scope']   = $scope;
		$state['p_queue']   = self::PUBLISH_DIRS;
		$state['p_pos']     = 0;
		$state['p_files']   = 0;
		$state['p_removed'] = 0;
		$state['p_tag']     = strtolower( wp_generate_password( 4, false, false ) );
		$state['p_lost']    = 0;
		unset( $state['published_now'], $state['publish_error'], $state['part'] );
		self::save( $state );
		return self::progress( $state );
	}

	/**
	 * Whether the copy is still the one that was built: its folder with its mark, and with the
	 * database its tables.
	 *
	 * @param array $state    State.
	 * @param bool  $database Whether the tables are needed.
	 * @return true|string
	 */
	private static function copy_intact( array $state, $database ) {
		global $wpdb;
		$marker = $state['dir'] . '/' . self::MARKER;
		$mark   = is_file( $marker ) ? json_decode( (string) file_get_contents( $marker ), true ) : null; // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- own file.
		if ( ! is_array( $mark ) || ! isset( $mark['id'] ) || $mark['id'] !== $state['id'] || ! is_dir( $state['dir'] . '/wp-content' ) || empty( $state['finished'] ) ) {
			return __( 'The folder of the copy is no longer the one that was built.', 'lighthouse-connector' );
		}
		if ( $database ) {
			if ( ! preg_match( '/^lhs[a-z0-9]+_$/', (string) $state['prefix'] ) ) {
				return __( 'Unexpected table prefix of the copy; nothing transferred.', 'lighthouse-connector' );
			}
			$tables = (array) $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $state['prefix'] ) . '%' ) );
			if ( ! in_array( $state['prefix'] . 'options', $tables, true ) || ! in_array( $state['prefix'] . 'posts', $tables, true ) ) {
				return __( 'The tables of the copy are incomplete; nothing transferred.', 'lighthouse-connector' );
			}
		}
		return true;
	}

	/**
	 * A table prefix of the transfer: n for the tables built for the site, o for its former tables.
	 *
	 * @param array  $state State.
	 * @param string $kind  n or o.
	 * @return string
	 */
	private static function publish_prefix( array $state, $kind ) {
		return 'lh' . $kind . $state['p_tag'] . '_';
	}

	/**
	 * Continues the transfer.
	 *
	 * @param array $state State.
	 * @return array
	 */
	private static function publish_step( array $state ) {
		global $wpdb;
		self::$pairs = self::pairs_between( $state['url'], $state['dir'], home_url(), untrailingslashit( wp_normalize_path( ABSPATH ) ) );
		// Tables arrive one by one: a table may point to one that follows later.
		$wpdb->query( 'SET FOREIGN_KEY_CHECKS = 0' );
		while ( ! self::out_of_time() ) {
			if ( 'pfiles' === $state['phase'] ) {
				$result = self::publish_files( $state );
			} elseif ( 'pprune' === $state['phase'] ) {
				$result = self::prune_files( $state );
			} elseif ( 'pdb' === $state['phase'] ) {
				$result = self::publish_tables( $state );
			} elseif ( 'pswap' === $state['phase'] ) {
				$result = self::swap_tables( $state );
			} elseif ( 'pclean' === $state['phase'] ) {
				$result = self::drop_old_tables( $state );
			} else {
				break;
			}
			if ( is_string( $result ) ) {
				return self::publish_fail( $state, $result );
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
	 * Whether a path below wp-content always keeps what the site has: the connector, the
	 * protection of the copy, the loader for trusted proxies, backups and parts of a transfer.
	 *
	 * @param string $rel Path below wp-content.
	 * @return bool
	 */
	private static function kept_on_site( $rel ) {
		$own = 'plugins/' . basename( untrailingslashit( wp_normalize_path( LHC_DIR ) ) );
		if ( $rel === $own || 0 === strpos( $rel, $own . '/' ) ) {
			return true;
		}
		if ( in_array( $rel, array( 'mu-plugins/lighthouse-staging.php', 'mu-plugins/lighthouse-connector-proxy.php' ), true ) ) {
			return true;
		}
		return '.lhpart' === substr( $rel, -7 ) || (bool) preg_match( '#^uploads/(backwpup-|wpvivid)#', $rel );
	}

	/**
	 * Copies the files of the copy that are new or changed since it was built to the site.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string
	 */
	private static function publish_files( array &$state ) {
		$from_root = $state['dir'] . '/wp-content';
		$to_root   = untrailingslashit( wp_normalize_path( WP_CONTENT_DIR ) );
		$since     = (int) $state['finished'];
		while ( ! self::out_of_time() ) {
			if ( ! $state['p_queue'] ) {
				$state['phase']   = 'pprune';
				$state['p_queue'] = self::PRUNE_DIRS;
				$state['p_pos']   = 0;
				return true;
			}
			$rel     = $state['p_queue'][0];
			$source  = $from_root . '/' . $rel;
			$entries = is_dir( $source ) && ! is_link( $source ) ? scandir( $source ) : array();
			$entries = array_values( array_diff( false === $entries ? array() : $entries, array( '.', '..' ) ) );
			$target  = $to_root . '/' . $rel;
			if ( $entries && ! is_dir( $target ) && ! wp_mkdir_p( $target ) ) {
				/* translators: %s: folder */
				return sprintf( __( 'The folder %s could not be created on the site.', 'lighthouse-connector' ), $rel );
			}
			for ( $i = $state['p_pos'], $n = count( $entries ); $i < $n; $i++ ) {
				if ( self::out_of_time() ) {
					$state['p_pos'] = $i;
					return true;
				}
				$sub  = $rel . '/' . $entries[ $i ];
				$path = $source . '/' . $entries[ $i ];
				if ( self::kept_on_site( $sub ) || is_link( $path ) ) {
					continue;
				}
				if ( is_dir( $path ) ) {
					$state['p_queue'][] = $sub;
					continue;
				}
				$to = $to_root . '/' . $sub;
				if ( file_exists( $to ) && (int) @filemtime( $path ) <= $since ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- unreadable files count as unchanged.
					continue;
				}
				if ( is_dir( $to ) ) {
					/* translators: %s: path */
					return sprintf( __( 'On the site, %s is a folder; in the copy it is a file.', 'lighthouse-connector' ), $sub );
				}
				$size = (int) @filesize( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- as above.
				if ( $size >= (int) apply_filters( 'lhc_staging_big_file', self::BIG ) ) {
					$done = self::copy_in_parts( $path, $to, $size, $state );
					if ( is_string( $done ) ) {
						return $done;
					}
					if ( ! $done ) {
						$state['p_pos'] = $i;
						return true;
					}
				} else {
					$tmp = $to . '.lhpart';
					if ( ! @copy( $path, $tmp ) || ! @rename( $tmp, $to ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.rename_rename -- reported below.
						@unlink( $tmp ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
						/* translators: %s: path */
						return sprintf( __( 'The file %s could not be transferred. Is there enough free space?', 'lighthouse-connector' ), $sub );
					}
				}
				++$state['p_files'];
			}
			array_shift( $state['p_queue'] );
			$state['p_pos'] = 0;
		}
		return true;
	}

	/**
	 * Deletes what the copy deleted: files and folders of plugins, themes and must-use plugins of
	 * the site that the copy no longer has and that did not change on the site since it was built.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string
	 */
	private static function prune_files( array &$state ) {
		$copy_root = $state['dir'] . '/wp-content';
		$live_root = untrailingslashit( wp_normalize_path( WP_CONTENT_DIR ) );
		$since     = (int) $state['finished'];
		while ( ! self::out_of_time() ) {
			if ( ! $state['p_queue'] ) {
				unset( $state['p_queue'], $state['p_pos'] );
				if ( 'all' === $state['p_scope'] ) {
					$state['phase']     = 'pdb';
					$state['p_tables']  = self::publish_tables_list( $state );
					$state['p_i']       = 0;
					$state['p_created'] = false;
					return true;
				}
				return self::finish_publish( $state );
			}
			$rel     = $state['p_queue'][0];
			$live    = $live_root . '/' . $rel;
			$entries = is_dir( $live ) && ! is_link( $live ) ? scandir( $live ) : array();
			$entries = array_values( array_diff( false === $entries ? array() : $entries, array( '.', '..' ) ) );
			for ( $i = $state['p_pos'], $n = count( $entries ); $i < $n; $i++ ) {
				if ( self::out_of_time() ) {
					$state['p_pos'] = $i;
					return true;
				}
				$sub  = $rel . '/' . $entries[ $i ];
				$path = $live . '/' . $entries[ $i ];
				if ( self::kept_on_site( $sub ) || is_link( $path ) ) {
					continue;
				}
				$counterpart = $copy_root . '/' . $sub;
				if ( is_dir( $path ) ) {
					if ( is_dir( $counterpart ) ) {
						$state['p_queue'][] = $sub;
					} elseif ( ! file_exists( $counterpart ) && ! self::changed_since( $path, $since ) ) {
						self::delete_tree( $path );
						++$state['p_removed'];
					}
					continue;
				}
				if ( ! file_exists( $counterpart ) && (int) @filemtime( $path ) <= $since ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
					wp_delete_file( $path );
					++$state['p_removed'];
				}
			}
			array_shift( $state['p_queue'] );
			$state['p_pos'] = 0;
		}
		return true;
	}

	/**
	 * Whether anything in a folder changed after a moment.
	 *
	 * @param string $dir   Folder.
	 * @param int    $since Moment.
	 * @return bool
	 */
	private static function changed_since( $dir, $since ) {
		$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $dir, FilesystemIterator::SKIP_DOTS ) );
		foreach ( $items as $item ) {
			if ( $item->getMTime() > $since ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Deletes a folder with everything in it.
	 *
	 * @param string $dir Folder.
	 */
	private static function delete_tree( $dir ) {
		$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $dir, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::CHILD_FIRST );
		foreach ( $items as $item ) {
			if ( $item->isDir() && ! $item->isLink() ) {
				@rmdir( $item->getPathname() ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
			} else {
				@unlink( $item->getPathname() ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
			}
		}
		@rmdir( $dir ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
	}

	/**
	 * The tables of the copy that take the place of tables of the site; the tables of the
	 * connector stay those of the site.
	 *
	 * @param array $state State.
	 * @return string[]
	 */
	private static function publish_tables_list( array $state ) {
		global $wpdb;
		$out = array();
		foreach ( (array) $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $state['prefix'] ) . '%' ) ) as $table ) {
			$suffix = substr( (string) $table, strlen( $state['prefix'] ) );
			if ( '' !== $suffix && 0 !== strpos( $suffix, 'lhc_' ) ) {
				$out[] = (string) $table;
			}
		}
		return $out;
	}

	/**
	 * The definition of a table of the copy for the site: under the name it has until the switch,
	 * with references to tables of the copy pointing to their counterparts built for the site.
	 *
	 * @param string $sql        CREATE TABLE of the table of the copy.
	 * @param string $copy       Table of the copy.
	 * @param string $new        Table built for the site.
	 * @param string $copy_prefix Table prefix of the copy.
	 * @param string $new_prefix  Table prefix of the tables built for the site.
	 * @return string Empty if the definition is not one of a table.
	 */
	public static function definition_for_site( $sql, $copy, $new, $copy_prefix, $new_prefix ) {
		$sql = preg_replace( '/^CREATE TABLE `' . preg_quote( $copy, '/' ) . '`/', 'CREATE TABLE `' . $new . '`', $sql, 1, $count );
		if ( ! $count ) {
			return '';
		}
		$sql = preg_replace( '/CONSTRAINT `[^`]+` (FOREIGN KEY|CHECK)\b/', '$1', $sql );
		return (string) preg_replace( '/\bREFERENCES `' . preg_quote( $copy_prefix, '/' ) . '([^`]+)`/', 'REFERENCES `' . $new_prefix . '$1`', $sql );
	}

	/**
	 * A row of the copy as the site gets it, or null when the site keeps its own.
	 *
	 * @param string $table Table of the copy.
	 * @param array  $row   Row.
	 * @param array  $state State.
	 * @return array|null
	 */
	private static function row_for_site( $table, array $row, array $state ) {
		global $wpdb;
		$copy   = (string) $state['prefix'];
		$base   = $wpdb->base_prefix;
		$suffix = substr( $table, strlen( $copy ) );
		if ( 'options' === $suffix && isset( $row['option_name'] ) ) {
			$name = (string) $row['option_name'];
			// The pairing of the connector and whether search engines may come stay those of the site.
			if ( 'blog_public' === $name || 0 === strpos( $name, 'lhc_' ) || 0 === strpos( $name, '_transient_lhc_' ) || 0 === strpos( $name, '_transient_timeout_lhc_' ) || 0 === strpos( $name, '_site_transient_lhc_' ) ) {
				return null;
			}
			if ( $copy . 'user_roles' === $name ) {
				$row['option_name'] = $base . 'user_roles';
			}
		}
		if ( 'usermeta' === $suffix && isset( $row['meta_key'] ) && 0 === strpos( (string) $row['meta_key'], $copy ) ) {
			$row['meta_key'] = $base . substr( (string) $row['meta_key'], strlen( $copy ) ); // phpcs:ignore WordPress.DB.SlowDBQuery.slow_db_query_meta_key -- not a query.
		}
		foreach ( $row as $column => $value ) {
			if ( null === $value || ( 'posts' === $suffix && 'guid' === $column ) ) {
				continue;
			}
			$row[ $column ] = self::replace( (string) $value );
		}
		return $row;
	}

	/**
	 * Builds the tables of the copy for the site, row by row, with the addresses and paths of the
	 * site, under a prefix of their own.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string
	 */
	private static function publish_tables( array &$state ) {
		global $wpdb;
		if ( $state['p_i'] >= count( $state['p_tables'] ) ) {
			$state['phase'] = 'pswap';
			return true;
		}
		$copy = $state['p_tables'][ $state['p_i'] ];
		$new  = self::publish_prefix( $state, 'n' ) . substr( $copy, strlen( $state['prefix'] ) );
		if ( empty( $state['p_created'] ) ) {
			$create = $wpdb->get_row( 'SHOW CREATE TABLE `' . esc_sql( $copy ) . '`', ARRAY_N );
			if ( ! $create || empty( $create[1] ) ) {
				/* translators: %s: table */
				return sprintf( __( 'The table %s could not be read.', 'lighthouse-connector' ), $copy );
			}
			$sql = self::definition_for_site( (string) $create[1], $copy, $new, $state['prefix'], self::publish_prefix( $state, 'n' ) );
			if ( '' === $sql ) {
				/* translators: %s: table */
				return sprintf( __( 'The table %s could not be created.', 'lighthouse-connector' ), $new );
			}
			$wpdb->query( 'DROP TABLE IF EXISTS `' . esc_sql( $new ) . '`' ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- generated name.
			if ( false === $wpdb->query( $sql ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the definition of a table of the copy.
				/* translators: 1: table, 2: error of the database */
				return sprintf( __( 'The table %1$s could not be created: %2$s', 'lighthouse-connector' ), $new, $wpdb->last_error );
			}
			$state['p_created'] = true;
			$state['cursor']    = null;
			$state['offset']    = 0;
			$state['key']       = self::row_key( $copy );
			$state['computed']  = self::computed_columns( $copy );
			$state['rows']      = self::rows_per_read( $copy );
		}
		$key      = isset( $state['key'] ) ? (array) $state['key'] : array();
		$computed = isset( $state['computed'] ) ? (array) $state['computed'] : array();
		$limit    = isset( $state['rows'] ) ? max( 1, (int) $state['rows'] ) : self::ROWS;
		while ( ! self::out_of_time() ) {
			if ( $key ) {
				$columns = '`' . implode( '`,`', array_map( 'esc_sql', $key ) ) . '`';
				$where   = '';
				if ( is_array( $state['cursor'] ) ) {
					$marks = implode( ',', array_fill( 0, count( $key ), '%s' ) );
					$where = $wpdb->prepare( ' WHERE (' . $columns . ') > (' . $marks . ')', array_map( 'strval', $state['cursor'] ) ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared, WordPress.DB.PreparedSQLPlaceholders.UnfinishedPrepare
				}
				$rows = $wpdb->get_results( 'SELECT * FROM `' . esc_sql( $copy ) . '`' . $where . ' ORDER BY ' . $columns . ' LIMIT ' . $limit, ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			} else {
				$rows = $wpdb->get_results( 'SELECT * FROM `' . esc_sql( $copy ) . '` LIMIT ' . (int) $state['offset'] . ', ' . $limit, ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			}
			if ( '' !== $wpdb->last_error ) {
				/* translators: 1: table, 2: error of the database */
				return sprintf( __( 'The table %1$s could not be read: %2$s', 'lighthouse-connector' ), $copy, $wpdb->last_error );
			}
			if ( ! $rows ) {
				++$state['p_i'];
				$state['p_created'] = false;
				return true;
			}
			$values  = array();
			$size    = 0;
			$written = array();
			foreach ( $rows as $row ) {
				$row = self::row_for_site( $copy, $row, $state );
				if ( null === $row ) {
					continue;
				}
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
					$error = self::insert( $new, $written, $values );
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
				++$state['p_i'];
				$state['p_created'] = false;
				return true;
			}
		}
		return true;
	}

	/**
	 * Puts the tables built for the site in place of its tables, all in one statement. Right
	 * before, the settings of the connector and whether search engines may come are taken over
	 * from the site as they are now.
	 *
	 * @param array $state State, changed in place.
	 * @return true|string
	 */
	private static function swap_tables( array &$state ) {
		global $wpdb;
		$new_prefix = self::publish_prefix( $state, 'n' );
		$old_prefix = self::publish_prefix( $state, 'o' );
		$options    = $new_prefix . 'options';
		$kept       = "option_name = 'blog_public' OR option_name LIKE 'lhc\\_%' OR option_name LIKE '\\_transient\\_lhc\\_%' OR option_name LIKE '\\_transient\\_timeout\\_lhc\\_%' OR option_name LIKE '\\_site\\_transient\\_lhc\\_%'";
		$wpdb->query( 'DELETE FROM `' . esc_sql( $options ) . '` WHERE ' . $kept ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared, WordPress.DB.PreparedSQLPlaceholders.LikeWildcardsInQuery -- fixed condition.
		// The state of this transfer is saved once more first, so that the site keeps it after the switch.
		$state['phase'] = 'pclean';
		self::save( $state );
		if ( false === $wpdb->query( 'INSERT INTO `' . esc_sql( $options ) . '` (option_name, option_value, autoload) SELECT option_name, option_value, autoload FROM `' . esc_sql( $wpdb->options ) . '` WHERE ' . $kept ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared, WordPress.DB.PreparedSQLPlaceholders.LikeWildcardsInQuery -- fixed condition.
			$state['phase'] = 'pswap';
			/* translators: %s: error of the database */
			return sprintf( __( 'The settings of the site could not be taken over: %s', 'lighthouse-connector' ), $wpdb->last_error );
		}
		$existing = array_flip( (array) $wpdb->get_col( 'SHOW TABLES' ) );
		$renames  = array();
		$old      = array();
		foreach ( $state['p_tables'] as $copy ) {
			$suffix = substr( $copy, strlen( $state['prefix'] ) );
			$live   = $wpdb->base_prefix . $suffix;
			if ( ! isset( $existing[ $new_prefix . $suffix ] ) ) {
				$state['phase'] = 'pswap';
				/* translators: %s: table */
				return sprintf( __( 'The table %s for the site is missing.', 'lighthouse-connector' ), $new_prefix . $suffix );
			}
			if ( isset( $existing[ $live ] ) ) {
				$renames[] = '`' . esc_sql( $live ) . '` TO `' . esc_sql( $old_prefix . $suffix ) . '`';
				$old[]     = $old_prefix . $suffix;
			}
			$renames[] = '`' . esc_sql( $new_prefix . $suffix ) . '` TO `' . esc_sql( $live ) . '`';
		}
		if ( false === $wpdb->query( 'RENAME TABLE ' . implode( ', ', $renames ) ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- generated names.
			$state['phase'] = 'pswap';
			/* translators: %s: error of the database */
			return sprintf( __( 'The database of the site could not be switched: %s', 'lighthouse-connector' ), $wpdb->last_error );
		}
		wp_cache_flush();
		$state['p_old'] = $old;
		return true;
	}

	/**
	 * Deletes the former tables of the site after the switch.
	 *
	 * @param array $state State, changed in place.
	 * @return true
	 */
	private static function drop_old_tables( array &$state ) {
		global $wpdb;
		$old = isset( $state['p_old'] ) ? (array) $state['p_old'] : array();
		while ( $old ) {
			if ( self::out_of_time() ) {
				$state['p_old'] = $old;
				return true;
			}
			$table = array_shift( $old );
			if ( 0 === strpos( (string) $table, self::publish_prefix( $state, 'o' ) ) ) {
				$live = $wpdb->base_prefix . substr( (string) $table, strlen( self::publish_prefix( $state, 'o' ) ) );
				$state['p_lost'] = ( isset( $state['p_lost'] ) ? (int) $state['p_lost'] : 0 ) + self::move_triggers( (string) $table, $live );
				$wpdb->query( 'DROP TABLE IF EXISTS `' . esc_sql( $table ) . '`' ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- generated name.
			}
		}
		$state['p_old'] = array();
		return self::finish_publish( $state );
	}

	/**
	 * Moves the triggers of a former table of the site to the table that took its place; a
	 * trigger belongs to its table and would go with it.
	 *
	 * @param string $old  Former table.
	 * @param string $live Table that took its place.
	 * @return int How many triggers could not be moved.
	 */
	private static function move_triggers( $old, $live ) {
		global $wpdb;
		$lost = 0;
		foreach ( (array) $wpdb->get_results( $wpdb->prepare( 'SHOW TRIGGERS WHERE `Table` = %s', $old ), ARRAY_A ) as $trigger ) {
			$name   = isset( $trigger['Trigger'] ) ? (string) $trigger['Trigger'] : '';
			$create = '' === $name ? null : $wpdb->get_row( 'SHOW CREATE TRIGGER `' . esc_sql( $name ) . '`', ARRAY_A );
			$sql    = is_array( $create ) && isset( $create['SQL Original Statement'] ) ? (string) $create['SQL Original Statement'] : '';
			$sql    = (string) preg_replace( '/\bON `?' . preg_quote( $old, '/' ) . '`?/', 'ON `' . $live . '`', $sql, 1, $count );
			if ( ! $count || false === $wpdb->query( 'DROP TRIGGER `' . esc_sql( $name ) . '`' ) || false === $wpdb->query( $sql ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the definition the database gave.
				++$lost;
			}
		}
		return $lost;
	}

	/**
	 * Ends the transfer; the copy stays ready.
	 *
	 * @param array $state State, changed in place.
	 * @return true
	 */
	private static function finish_publish( array &$state ) {
		$state['status']          = 'ready';
		$state['phase']           = 'done';
		$state['published']       = time();
		$state['published_scope'] = $state['p_scope'];
		$state['published_now']   = true;
		unset( $state['p_queue'], $state['p_pos'], $state['p_tables'], $state['p_i'], $state['p_created'], $state['p_old'], $state['cursor'], $state['offset'], $state['key'], $state['computed'], $state['rows'], $state['part'] );
		if ( 'all' === $state['p_scope'] ) {
			wp_cache_flush();
		}
		return true;
	}

	/**
	 * Ends a transfer that went wrong: the tables built for the site go, the copy stays ready,
	 * and the answer names what went wrong.
	 *
	 * @param array  $state   State.
	 * @param string $message What went wrong.
	 * @return array
	 */
	private static function publish_fail( array $state, $message ) {
		global $wpdb;
		if ( ! empty( $state['p_tag'] ) && 'pclean' !== $state['phase'] ) {
			foreach ( (array) $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( self::publish_prefix( $state, 'n' ) ) . '%' ) ) as $table ) {
				$wpdb->query( 'DROP TABLE IF EXISTS `' . esc_sql( $table ) . '`' ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- generated name.
			}
		}
		/* translators: 1: what went wrong, 2: number of files */
		$text                   = sprintf( __( 'Transfer cancelled: %1$s Files already transferred (%2$s) stay; the backup made before restores the former state.', 'lighthouse-connector' ), $message, number_format_i18n( isset( $state['p_files'] ) ? (int) $state['p_files'] : 0 ) );
		$state['status']        = 'ready';
		$state['phase']         = 'done';
		$state['publish_error'] = $text;
		unset( $state['p_queue'], $state['p_pos'], $state['p_tables'], $state['p_i'], $state['p_created'], $state['p_old'], $state['cursor'], $state['offset'], $state['key'], $state['computed'], $state['rows'], $state['part'], $state['published_now'] );
		self::save( $state );
		return array(
			'status'  => 'failed',
			'percent' => 0,
			'message' => $text,
		);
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
		LHC_Temp::drop_old( $dir, 'lighthouse-staging-check-*.txt' );
		$name  = 'lighthouse-staging-check-' . strtolower( wp_generate_password( 8, false, false ) ) . '.txt';
		$token = wp_generate_password( 24, false, false );
		LHC_Temp::drop_at_end( $dir . '/' . $name );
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
