<?php
/**
 * A backup of the site for Lighthouse: the database as SQL and the WordPress folder as files,
 * built in small parts one after the other. Lighthouse fetches every part before the next one
 * is built, so the site never holds more than one of them.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Builds the parts of a backup.
 */
class LHC_Backup {

	const OPTION = 'lhc_backup';

	/**
	 * How long a backup nobody continues is kept, the seconds one step works, the size of the
	 * SQL text and of the files of one part, the files of one part, and the size of a piece.
	 */
	const TTL        = 21600;
	const BUDGET     = 8;
	const SQL_BYTES  = 8388608;
	const PART_BYTES = 33554432;
	const PART_FILES = 2000;
	const CHUNK      = 786432;
	const LIST_PAGE  = 2000;

	/**
	 * Files that are compressed already; they are stored as they are.
	 */
	const STORED = array( 'jpg', 'jpeg', 'png', 'gif', 'webp', 'avif', 'zip', 'gz', 'bz2', 'xz', '7z', 'rar', 'mp3', 'mp4', 'm4a', 'm4v', 'mov', 'webm', 'ogg', 'pdf', 'woff', 'woff2', 'docx', 'xlsx', 'pptx' );

	/**
	 * Folders under the WordPress folder that hold nothing worth keeping.
	 */
	const SKIPPED = array( 'wp-content/cache', 'wp-content/upgrade', 'wp-content/upgrade-temp-backup' );

	/**
	 * Starts a backup. One that was still under way is dropped.
	 *
	 * @param array $args database and files: which of the two to take; both when neither is named.
	 * @return array|WP_Error
	 */
	public static function start( array $args ) {
		if ( ! class_exists( 'ZipArchive' ) ) {
			return new WP_Error( 'lhc_zip', __( 'The site cannot build archives: the ZIP extension of PHP is missing.', 'lighthouse-connector' ) );
		}
		self::clear();
		$database = ! isset( $args['database'] ) || ! empty( $args['database'] );
		$files    = ! isset( $args['files'] ) || ! empty( $args['files'] );
		if ( ! $database && ! $files ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		$base = trailingslashit( wp_normalize_path( get_temp_dir() ) );
		$root = trailingslashit( wp_normalize_path( (string) realpath( ABSPATH ) ) );
		if ( ! wp_is_writable( $base ) ) {
			$base = trailingslashit( wp_normalize_path( WP_CONTENT_DIR ) );
		}
		$dir = $base . 'lhc-backup-' . strtolower( wp_generate_password( 32, false, false ) );
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_mkdir -- a folder only the web server reads.
		if ( ! mkdir( $dir, 0700 ) ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		// Should the folder lie under the web address, nothing in it is handed out.
		file_put_contents( $dir . '/index.php', "<?php\n// Silence is golden.\n" ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
		file_put_contents( $dir . '/.htaccess', "Require all denied\n" ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
		// An incremental backup leaves out the tables whose check Lighthouse names, lists its files
		// first and sends only the ones Lighthouse asks for.
		$incremental = ! empty( $args['incremental'] );
		$known       = array();
		if ( $incremental && isset( $args['known'] ) && is_array( $args['known'] ) ) {
			foreach ( $args['known'] as $table => $check ) {
				if ( is_string( $table ) && is_string( $check ) && '' !== $check && strlen( $table ) <= 200 && strlen( $check ) <= 200 ) {
					$known[ $table ] = $check;
				}
			}
		}
		$state = array(
			'id'       => strtolower( wp_generate_password( 16, false, false ) ),
			'slot'     => LHC_State::slot(),
			'dir'      => $dir,
			'inside'   => 0 === strpos( $dir, $root ) ? substr( $dir, strlen( $root ) ) : '',
			'started'  => time(),
			'expires'  => time() + self::TTL,
			'database' => $database,
			'files'    => $files,
			'phase'    => $database ? 'db' : 'files',
			'n'        => 0,
			'part'     => null,
			'tables'   => null,
			'views'    => 0,
			't'        => 0,
			'last'     => null,
			'offset'   => 0,
			'opened'   => false,
			'rows'     => 0,
			'list_pos' => -1,
			'total'    => 0,
			'taken'    => 0,
			'left_out' => 0,
			'log'      => array(),
			'inc'      => $incremental,
			'known'    => $known,
			'order'    => array(),
			'head'     => false,
			'tail'     => false,
			'check'    => '',
			'listed'   => false,
			'page'     => array( 0, 0 ),
			'line'     => 0,
			'range'    => 0,
		);
		self::save( $state );
		$out = self::status( $state );
		unset( $out['quiet'] );
		$out['message'] = __( 'Backup started.', 'lighthouse-connector' );
		return $out;
	}

	/**
	 * Works for a few seconds: on the next part, unless one waits to be fetched.
	 *
	 * @return array|WP_Error
	 */
	public static function step() {
		$state = self::load();
		if ( is_wp_error( $state ) ) {
			return $state;
		}
		if ( $state['part'] || 'done' === $state['phase'] ) {
			return self::status( $state );
		}
		if ( ! empty( $state['inc'] ) && 'files' === $state['phase'] && $state['list_pos'] >= 0 && ! $state['listed'] ) {
			// The list waits to be read and answered.
			return self::status( $state );
		}
		$state['expires'] = time() + self::TTL;
		if ( 'db' === $state['phase'] ) {
			$state = empty( $state['inc'] ) ? self::step_database( $state ) : self::step_tables( $state );
		} else {
			$state = self::step_files( $state );
		}
		if ( is_wp_error( $state ) ) {
			self::clear();
			return $state;
		}
		self::save( $state );
		return self::told( $state );
	}

	/**
	 * One piece of the part that waits to be fetched.
	 *
	 * @param array $args n, offset.
	 * @return array|WP_Error
	 */
	public static function read( array $args ) {
		$state = self::load();
		if ( is_wp_error( $state ) ) {
			return $state;
		}
		$part   = $state['part'];
		$offset = isset( $args['offset'] ) ? (int) $args['offset'] : -1;
		if ( ! $part || ! isset( $args['n'] ) || (int) $args['n'] !== (int) $part['n'] || $offset < 0 || $offset > $part['size'] || ! is_file( $part['path'] ) ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- a part of a local file is read, which WP_Filesystem cannot do.
		$handle = fopen( $part['path'], 'rb' );
		fseek( $handle, $offset );
		$data = $offset < $part['size'] ? fread( $handle, self::CHUNK ) : '';
		fclose( $handle );
		// phpcs:enable
		$data = false === $data ? '' : $data;
		return array(
			'offset' => $offset,
			'data'   => base64_encode( $data ), // phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode -- binary content in a JSON answer.
			'eof'    => $offset + strlen( $data ) >= $part['size'],
			'quiet'  => true,
		);
	}

	/**
	 * The part has arrived: it is removed, and the next step builds the next one.
	 *
	 * @param array $args n.
	 * @return array|WP_Error
	 */
	public static function done( array $args ) {
		$state = self::load();
		if ( is_wp_error( $state ) ) {
			return $state;
		}
		if ( ! $state['part'] || ! isset( $args['n'] ) || (int) $args['n'] !== (int) $state['part']['n'] ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		wp_delete_file( $state['part']['path'] );
		$state['part'] = null;
		++$state['n'];
		self::save( $state );
		return self::told( $state );
	}

	/**
	 * One page of the list of files of an incremental backup: path, size, modification time and
	 * mode of each file, from a line on.
	 *
	 * @param array $args from.
	 * @return array|WP_Error
	 */
	public static function listing( array $args ) {
		$state = self::load();
		if ( is_wp_error( $state ) ) {
			return $state;
		}
		$from = isset( $args['from'] ) ? (int) $args['from'] : -1;
		if ( empty( $state['inc'] ) || $state['list_pos'] < 0 || $state['listed'] || $from < 0 || $from > $state['total'] ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- the list is read line by line.
		$in = fopen( $state['dir'] . '/files.list', 'rb' );
		if ( ! $in ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		// The page after the one before goes on where that one ended; any other line is counted to.
		$line = 0;
		if ( (int) $state['page'][0] === $from ) {
			fseek( $in, (int) $state['page'][1] );
			$line = $from;
		}
		while ( $line < $from && false !== fgets( $in ) ) {
			++$line;
		}
		$entries = array();
		$taken   = 0;
		while ( $taken < self::LIST_PAGE ) {
			$raw = fgets( $in );
			if ( false === $raw ) {
				break;
			}
			$parts = explode( "\t", rtrim( $raw, "\n" ), 4 );
			if ( 4 !== count( $parts ) ) {
				$parts = array( 0, 0, 0, '' );
			}
			$entries[] = array( $parts[3], (int) $parts[0], (int) $parts[1], (int) $parts[2] );
			++$taken;
		}
		$state['page'] = array( $from + count( $entries ), ftell( $in ) );
		fclose( $in );
		// phpcs:enable
		self::save( $state );
		$next = $from + count( $entries );
		return array(
			'entries' => $entries,
			'next'    => $next >= $state['total'] ? -1 : $next,
			'quiet'   => true,
		);
	}

	/**
	 * The files of the list an incremental backup sends, as ranges of lines; the others are
	 * left out because Lighthouse holds them already.
	 *
	 * @param array $args ranges.
	 * @return array|WP_Error
	 */
	public static function want( array $args ) {
		$state = self::load();
		if ( is_wp_error( $state ) ) {
			return $state;
		}
		if ( empty( $state['inc'] ) || $state['list_pos'] < 0 || $state['listed'] || ! isset( $args['ranges'] ) || ! is_array( $args['ranges'] ) ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		$ranges = array();
		$last   = 0;
		foreach ( $args['ranges'] as $range ) {
			if ( ! is_array( $range ) || 2 !== count( $range ) ) {
				return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
			}
			$from = (int) $range[0];
			$to   = (int) $range[1];
			if ( $from < $last || $to <= $from || $to > $state['total'] ) {
				return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
			}
			$ranges[] = array( $from, $to );
			$last     = $to;
		}
		file_put_contents( $state['dir'] . '/want.json', wp_json_encode( $ranges ) ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
		$state['listed']   = true;
		$state['list_pos'] = 0;
		$state['line']     = 0;
		$state['range']    = 0;
		if ( ! $ranges ) {
			$state['phase'] = 'done';
		}
		self::save( $state );
		return self::told( $state );
	}

	/**
	 * Ends a backup and removes what it left on the site.
	 *
	 * @return array
	 */
	public static function cancel() {
		$state   = get_option( self::OPTION, array() );
		$aborted = is_array( $state ) && ! empty( $state['id'] ) && 'done' !== $state['phase'];
		self::clear();
		// Clearing up after a backup that was handed over is not worth a line of the log.
		return $aborted
			? array(
				'removed' => true,
				'message' => __( 'Backup cancelled.', 'lighthouse-connector' ),
			)
			: array(
				'removed' => true,
				'quiet'   => true,
			);
	}

	/**
	 * The answer to a step: quiet while the backup is under way, with a line for the log of the
	 * site once everything was handed over.
	 *
	 * @param array $state Backup.
	 * @return array
	 */
	private static function told( array $state ) {
		$out = self::status( $state );
		if ( 'done' === $out['status'] ) {
			unset( $out['quiet'] );
			/* translators: 1: number of tables, 2: number of files */
			$out['message'] = sprintf( __( 'Backup handed over: %1$d tables, %2$d files.', 'lighthouse-connector' ), count( (array) $state['tables'] ), $state['taken'] );
		}
		return $out;
	}

	/**
	 * Removes a backup nobody continued.
	 */
	public static function prune() {
		$state = get_option( self::OPTION, array() );
		if ( is_array( $state ) && ! empty( $state['expires'] ) && (int) $state['expires'] < time() ) {
			self::clear();
		}
	}

	/**
	 * Removes the backup under way with its folder.
	 */
	public static function clear() {
		$state = get_option( self::OPTION, array() );
		$dir   = is_array( $state ) && isset( $state['dir'] ) ? (string) $state['dir'] : '';
		// Only a folder this class made is removed, whatever the stored path says.
		if ( '' !== $dir && 0 === strpos( basename( $dir ), 'lhc-backup-' ) && is_dir( $dir ) ) {
			foreach ( (array) scandir( $dir ) as $name ) {
				if ( '.' !== $name && '..' !== $name && is_file( $dir . '/' . $name ) ) {
					wp_delete_file( $dir . '/' . $name );
				}
			}
			rmdir( $dir ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_rmdir
		}
		delete_option( self::OPTION );
	}

	/**
	 * Writes the next part of the database: as much SQL as fits into one part or one step.
	 *
	 * @param array $state Backup.
	 * @return array|WP_Error
	 */
	private static function step_database( array $state ) {
		global $wpdb;
		if ( null === $state['tables'] ) {
			$live            = LHC_Staging::live_tables();
			$state['tables'] = $live['tables'];
			$state['views']  = (int) $live['views'];
		}
		$file = $state['dir'] . '/part.sql';
		$out  = fopen( $file, 'wb' ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fopen
		if ( ! $out ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		$bytes = 0;
		$write = function ( $text ) use ( $out, &$bytes ) {
			$bytes += strlen( $text );
			fwrite( $out, $text ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fwrite
		};
		if ( 0 === $state['n'] ) {
			$write( '-- ' . home_url() . "\n-- " . gmdate( 'Y-m-d H:i:s' ) . " UTC\n-- WordPress " . get_bloginfo( 'version' ) . ', table prefix ' . $wpdb->prefix . ', ' . $wpdb->db_server_info() . "\n\n" );
			$write( 'SET NAMES ' . ( $wpdb->charset ? preg_replace( '/[^a-z0-9_]/i', '', $wpdb->charset ) : 'utf8mb4' ) . ";\nSET FOREIGN_KEY_CHECKS=0;\nSET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\nSET time_zone='+00:00';\n\n" );
		}
		$start = microtime( true );
		$count = count( $state['tables'] );
		while ( $state['t'] < $count && $bytes < self::SQL_BYTES && microtime( true ) - $start < self::BUDGET ) {
			$table = $state['tables'][ $state['t'] ];
			$name  = '`' . str_replace( '`', '``', $table ) . '`';
			if ( ! $state['opened'] ) {
				// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the name of a table of this database.
				$create = $wpdb->get_row( 'SHOW CREATE TABLE ' . $name, ARRAY_N );
				if ( ! $create || empty( $create[1] ) ) {
					/* translators: %s: name of a table */
					$state['log'][] = sprintf( __( 'Table %s could not be read and is missing.', 'lighthouse-connector' ), $table );
					++$state['t'];
					continue;
				}
				$write( '-- ' . $table . ' (' . gmdate( 'H:i:s' ) . " UTC)\nDROP TABLE IF EXISTS " . $name . ";\n" . $create[1] . ";\n\n" );
				$state['opened'] = true;
				$state['last']   = null;
				$state['offset'] = 0;
			}
			$key   = LHC_Staging::row_key( $table );
			$limit = LHC_Staging::rows_per_read( $table );
			$where = '';
			$order = '';
			if ( $key ) {
				$columns = '`' . implode( '`,`', array_map( 'esc_sql', $key ) ) . '`';
				$order   = ' ORDER BY ' . $columns;
				if ( is_array( $state['last'] ) ) {
					$where = ' WHERE (' . $columns . ') > (' . implode( ',', array_map( array( __CLASS__, 'quoted' ), $state['last'] ) ) . ')';
				}
			}
			// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- names of this database, values quoted by this class.
			$rows = $wpdb->get_results( 'SELECT * FROM ' . $name . $where . $order . ' LIMIT ' . ( $key ? '' : (int) $state['offset'] . ',' ) . (int) $limit, ARRAY_A );
			if ( ! $rows ) {
				$write( "\n" );
				++$state['t'];
				$state['opened'] = false;
				continue;
			}
			$types    = self::column_types( $table );
			$computed = LHC_Staging::computed_columns( $table );
			$fields   = array_values( array_diff( array_keys( $rows[0] ), $computed ) );
			$values   = array();
			foreach ( $rows as $row ) {
				$cells = array();
				foreach ( $fields as $field ) {
					$cells[] = self::value( $row[ $field ], isset( $types[ $field ] ) ? $types[ $field ] : '' );
				}
				$values[] = '(' . implode( ',', $cells ) . ')';
			}
			$write( 'INSERT INTO ' . $name . ' (`' . implode( '`,`', array_map( 'esc_sql', $fields ) ) . "`) VALUES\n" . implode( ",\n", $values ) . ";\n" );
			$state['rows']   += count( $rows );
			$state['offset'] += count( $rows );
			if ( $key ) {
				$end           = end( $rows );
				$state['last'] = array();
				foreach ( $key as $column ) {
					$state['last'][] = $end[ $column ];
				}
			}
		}
		$finished = $state['t'] >= $count;
		if ( $finished ) {
			$write( self::views_and_triggers() . "SET FOREIGN_KEY_CHECKS=1;\n" );
		}
		fclose( $out ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
		$part = $state['dir'] . '/part-' . $state['n'] . '.zip';
		$zip  = new ZipArchive();
		if ( true !== $zip->open( $part, ZipArchive::CREATE | ZipArchive::OVERWRITE ) || ! $zip->addFile( $file, 'part.sql' ) || ! $zip->close() ) {
			return new WP_Error( 'lhc_tmp', __( 'The archive could not be written.', 'lighthouse-connector' ) );
		}
		wp_delete_file( $file );
		$state['part'] = self::part( $state, $part, 'db', $finished );
		if ( $finished ) {
			$state['phase'] = $state['files'] ? 'files' : 'done';
		}
		return $state;
	}

	/**
	 * The next part of the database of an incremental backup: the head, one table or a piece of
	 * one, or the tail. Every part holds SQL of one of them only. A table whose check is the one
	 * Lighthouse knows is not dumped; the order of all pieces is noted for Lighthouse.
	 *
	 * @param array $state Backup.
	 * @return array|WP_Error
	 */
	private static function step_tables( array $state ) {
		global $wpdb;
		if ( null === $state['tables'] ) {
			$live            = LHC_Staging::live_tables();
			$state['tables'] = $live['tables'];
			$state['views']  = (int) $live['views'];
		}
		$file = $state['dir'] . '/part.sql';
		$out  = fopen( $file, 'wb' ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fopen
		if ( ! $out ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		$bytes  = 0;
		$write  = function ( $text ) use ( $out, &$bytes ) {
			$bytes += strlen( $text );
			fwrite( $out, $text ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fwrite
		};
		$finish = function ( $state, $table, $end, $check ) use ( $out, $file ) {
			fclose( $out ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
			$part = $state['dir'] . '/part-' . $state['n'] . '.zip';
			$zip  = new ZipArchive();
			if ( true !== $zip->open( $part, ZipArchive::CREATE | ZipArchive::OVERWRITE ) || ! $zip->addFile( $file, 'part.sql' ) || ! $zip->close() ) {
				return new WP_Error( 'lhc_tmp', __( 'The archive could not be written.', 'lighthouse-connector' ) );
			}
			wp_delete_file( $file );
			$state['part']          = self::part( $state, $part, 'db', false );
			$state['part']['table'] = $table;
			$state['part']['end']   = (bool) $end;
			$state['part']['check'] = (string) $check;
			return $state;
		};
		if ( ! $state['head'] ) {
			$write( '-- ' . home_url() . "\n-- " . gmdate( 'Y-m-d H:i:s' ) . " UTC\n-- WordPress " . get_bloginfo( 'version' ) . ', table prefix ' . $wpdb->prefix . ', ' . $wpdb->db_server_info() . "\n\n" );
			$write( 'SET NAMES ' . ( $wpdb->charset ? preg_replace( '/[^a-z0-9_]/i', '', $wpdb->charset ) : 'utf8mb4' ) . ";\nSET FOREIGN_KEY_CHECKS=0;\nSET SQL_MODE='NO_AUTO_VALUE_ON_ZERO';\nSET time_zone='+00:00';\n\n" );
			$state['head']    = true;
			$state['order'][] = array(
				'n'    => '#head',
				'c'    => '',
				'same' => false,
			);
			return $finish( $state, '#head', true, '' );
		}
		$start = microtime( true );
		$count = count( $state['tables'] );
		while ( $state['t'] < $count && $bytes < self::SQL_BYTES && microtime( true ) - $start < self::BUDGET ) {
			$table = $state['tables'][ $state['t'] ];
			$name  = '`' . str_replace( '`', '``', $table ) . '`';
			if ( ! $state['opened'] ) {
				// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the name of a table of this database.
				$create = $wpdb->get_row( 'SHOW CREATE TABLE ' . $name, ARRAY_N );
				if ( ! $create || empty( $create[1] ) ) {
					/* translators: %s: name of a table */
					$state['log'][] = sprintf( __( 'Table %s could not be read and is missing.', 'lighthouse-connector' ), $table );
					++$state['t'];
					continue;
				}
				$check = self::table_check( $table, (string) $create[1] );
				if ( '' !== $check && isset( $state['known'][ $table ] ) && $state['known'][ $table ] === $check ) {
					$state['order'][] = array(
						'n'    => $table,
						'c'    => $check,
						'same' => true,
					);
					++$state['t'];
					continue;
				}
				$write( '-- ' . $table . "\nDROP TABLE IF EXISTS " . $name . ";\n" . $create[1] . ";\n\n" );
				$state['opened']  = true;
				$state['last']    = null;
				$state['offset']  = 0;
				$state['check']   = $check;
				$state['order'][] = array(
					'n'    => $table,
					'c'    => $check,
					'same' => false,
				);
			}
			$key   = LHC_Staging::row_key( $table );
			$limit = LHC_Staging::rows_per_read( $table );
			$where = '';
			$order = '';
			if ( $key ) {
				$columns = '`' . implode( '`,`', array_map( 'esc_sql', $key ) ) . '`';
				$order   = ' ORDER BY ' . $columns;
				if ( is_array( $state['last'] ) ) {
					$where = ' WHERE (' . $columns . ') > (' . implode( ',', array_map( array( __CLASS__, 'quoted' ), $state['last'] ) ) . ')';
				}
			}
			// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- names of this database, values quoted by this class.
			$rows = $wpdb->get_results( 'SELECT * FROM ' . $name . $where . $order . ' LIMIT ' . ( $key ? '' : (int) $state['offset'] . ',' ) . (int) $limit, ARRAY_A );
			if ( ! $rows ) {
				$write( "\n" );
				++$state['t'];
				$state['opened'] = false;
				return $finish( $state, $table, true, $state['check'] );
			}
			$types    = self::column_types( $table );
			$computed = LHC_Staging::computed_columns( $table );
			$fields   = array_values( array_diff( array_keys( $rows[0] ), $computed ) );
			$values   = array();
			foreach ( $rows as $row ) {
				$cells = array();
				foreach ( $fields as $field ) {
					$cells[] = self::value( $row[ $field ], isset( $types[ $field ] ) ? $types[ $field ] : '' );
				}
				$values[] = '(' . implode( ',', $cells ) . ')';
			}
			$write( 'INSERT INTO ' . $name . ' (`' . implode( '`,`', array_map( 'esc_sql', $fields ) ) . "`) VALUES\n" . implode( ",\n", $values ) . ";\n" );
			$state['rows']   += count( $rows );
			$state['offset'] += count( $rows );
			if ( $key ) {
				$end           = end( $rows );
				$state['last'] = array();
				foreach ( $key as $column ) {
					$state['last'][] = $end[ $column ];
				}
			}
		}
		if ( $bytes > 0 ) {
			// A table that goes on in the next part.
			return $finish( $state, $state['tables'][ $state['t'] ], false, $state['check'] );
		}
		if ( $state['t'] < $count ) {
			fclose( $out ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
			wp_delete_file( $file );
			return $state;
		}
		$write( self::views_and_triggers() . "SET FOREIGN_KEY_CHECKS=1;\n" );
		$state['tail']    = true;
		$state['order'][] = array(
			'n'    => '#tail',
			'c'    => '',
			'same' => false,
		);
		$state['phase']   = $state['files'] ? 'files' : 'done';
		return $finish( $state, '#tail', true, '' );
	}

	/**
	 * What tells whether a table changed: its checksum, rows and next id as the database names
	 * them, and its definition. Empty when the database gives no checksum; the table is then
	 * always dumped.
	 *
	 * @param string $table  Table.
	 * @param string $create Its definition.
	 * @return string
	 */
	private static function table_check( $table, $create ) {
		global $wpdb;
		$name = '`' . str_replace( '`', '``', $table ) . '`';
		// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared, WordPress.DB.DirectDatabaseQuery -- the name of a table of this database.
		$sum = $wpdb->get_row( 'CHECKSUM TABLE ' . $name, ARRAY_N );
		if ( ! $sum || ! isset( $sum[1] ) || null === $sum[1] || '' === (string) $sum[1] ) {
			return '';
		}
		// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared, WordPress.DB.DirectDatabaseQuery -- the name of a table of this database.
		$rows = (int) $wpdb->get_var( 'SELECT COUNT(*) FROM ' . $name );
		return (string) $sum[1] . ':' . $rows . ':' . substr( hash( 'sha256', preg_replace( '/ AUTO_INCREMENT=\d+/', '', $create ) ), 0, 24 );
	}

	/**
	 * Lists the files once, then packs the next of them into a part.
	 *
	 * @param array $state Backup.
	 * @return array|WP_Error
	 */
	private static function step_files( array $state ) {
		$root = untrailingslashit( wp_normalize_path( (string) realpath( ABSPATH ) ) );
		$list = $state['dir'] . '/files.list';
		// phpcs:disable WordPress.WP.AlternativeFunctions -- the list is read and written line by line.
		if ( $state['list_pos'] < 0 ) {
			$skip = self::SKIPPED;
			if ( '' !== $state['inside'] ) {
				$skip[] = $state['inside'];
			}
			// A staging copy inside the site is built from the site and is not part of the backup.
			$staging = LHC_Staging::state();
			if ( $staging && ! empty( $staging['dir'] ) && 0 === strpos( (string) $staging['dir'], $root . '/' ) ) {
				$skip[] = substr( (string) $staging['dir'], strlen( $root ) + 1 );
			}
			$out   = fopen( $list, 'wb' );
			$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $root, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::LEAVES_ONLY, RecursiveIteratorIterator::CATCH_GET_CHILD );
			foreach ( $items as $item ) {
				$rel = substr( wp_normalize_path( $item->getPathname() ), strlen( $root ) + 1 );
				// Links are left out, and so is what a line of the list could not name.
				if ( $item->isLink() || ! $item->isFile() || false !== strpos( $rel, "\n" ) || 0 === strpos( basename( $rel ), '.lhc-part-' ) ) {
					++$state['left_out'];
					continue;
				}
				foreach ( $skip as $folder ) {
					if ( 0 === strpos( $rel, $folder . '/' ) ) {
						continue 2;
					}
				}
				if ( empty( $state['inc'] ) ) {
					fwrite( $out, $rel . "\n" );
				} else {
					fwrite( $out, (int) $item->getSize() . "\t" . (int) $item->getMTime() . "\t" . ( (int) $item->getPerms() & 0777 ) . "\t" . $rel . "\n" );
				}
				++$state['total'];
			}
			fclose( $out );
			$state['list_pos'] = 0;
			return $state;
		}
		$in = fopen( $list, 'rb' );
		fseek( $in, $state['list_pos'] );
		$ranges = array();
		if ( ! empty( $state['inc'] ) ) {
			$ranges = json_decode( (string) file_get_contents( $state['dir'] . '/want.json' ), true );
			$ranges = is_array( $ranges ) ? $ranges : array();
		}
		$wanted = count( $ranges );
		$part   = $state['dir'] . '/part-' . $state['n'] . '.zip';
		$zip    = new ZipArchive();
		$bytes  = 0;
		$added  = 0;
		if ( ! $in || true !== $zip->open( $part, ZipArchive::CREATE | ZipArchive::OVERWRITE ) ) {
			return new WP_Error( 'lhc_tmp', __( 'The archive could not be written.', 'lighthouse-connector' ) );
		}
		while ( $bytes < self::PART_BYTES && $added < self::PART_FILES ) {
			$line = fgets( $in );
			if ( false === $line ) {
				break;
			}
			$rel = rtrim( $line, "\n" );
			if ( ! empty( $state['inc'] ) ) {
				// Only the lines Lighthouse asked for.
				$number = $state['line'];
				++$state['line'];
				while ( $state['range'] < $wanted && $number >= (int) $ranges[ $state['range'] ][1] ) {
					++$state['range'];
				}
				if ( $state['range'] >= $wanted ) {
					break;
				}
				if ( $number < (int) $ranges[ $state['range'] ][0] ) {
					continue;
				}
				$fields = explode( "\t", $rel, 4 );
				$rel    = 4 === count( $fields ) ? $fields[3] : '';
			}
			$full = $root . '/' . $rel;
			if ( '' === $rel || ! is_file( $full ) || ! is_readable( $full ) || is_link( $full ) ) {
				// Gone or locked since the list was taken.
				++$state['left_out'];
				if ( count( $state['log'] ) < 40 ) {
					/* translators: %s: path of a file */
					$state['log'][] = sprintf( __( 'Not readable, left out: %s', 'lighthouse-connector' ), $rel );
				}
				continue;
			}
			$zip->addFile( $full, $rel );
			if ( in_array( strtolower( pathinfo( $rel, PATHINFO_EXTENSION ) ), self::STORED, true ) ) {
				$zip->setCompressionName( $rel, ZipArchive::CM_STORE );
			}
			$bytes += (int) filesize( $full );
			++$added;
		}
		$state['list_pos'] = ftell( $in );
		$finished          = feof( $in ) || false === fgets( $in ) || ( ! empty( $state['inc'] ) && $state['range'] >= $wanted );
		fclose( $in );
		// phpcs:enable
		if ( 0 === $added ) {
			$zip->close();
			if ( is_file( $part ) ) {
				wp_delete_file( $part );
			}
			if ( $finished ) {
				$state['phase'] = 'done';
			}
			return $state;
		}
		if ( ! $zip->close() ) {
			return new WP_Error( 'lhc_tmp', __( 'The archive could not be written.', 'lighthouse-connector' ) );
		}
		$state['taken'] += $added;
		$state['part']   = self::part( $state, $part, 'files', $finished );
		if ( $finished ) {
			$state['phase'] = 'done';
		}
		return $state;
	}

	/**
	 * Describes a part that waits to be fetched.
	 *
	 * @param array  $state Backup.
	 * @param string $path  File of the part.
	 * @param string $kind  db or files.
	 * @param bool   $last  The last part of its kind.
	 * @return array
	 */
	private static function part( array $state, $path, $kind, $last ) {
		return array(
			'n'      => $state['n'],
			'kind'   => $kind,
			'path'   => $path,
			'size'   => (int) filesize( $path ),
			'sha256' => (string) hash_file( 'sha256', $path ),
			'last'   => (bool) $last,
		);
	}

	/**
	 * The views and triggers of the site as SQL, without the account that defined them.
	 *
	 * @return string
	 */
	private static function views_and_triggers() {
		global $wpdb;
		$sql  = '';
		$like = $wpdb->esc_like( $wpdb->base_prefix ) . '%';
		foreach ( (array) $wpdb->get_results( $wpdb->prepare( 'SHOW FULL TABLES LIKE %s', $like ), ARRAY_N ) as $row ) {
			if ( ! isset( $row[1] ) || 'VIEW' !== strtoupper( (string) $row[1] ) ) {
				continue;
			}
			$name = '`' . str_replace( '`', '``', (string) $row[0] ) . '`';
			// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the name of a view of this database.
			$create = $wpdb->get_row( 'SHOW CREATE VIEW ' . $name, ARRAY_N );
			if ( $create && ! empty( $create[1] ) ) {
				$sql .= 'DROP VIEW IF EXISTS ' . $name . ";\n" . preg_replace( '/\sDEFINER=`[^`]*`@`[^`]*`/', '', (string) $create[1] ) . ";\n\n";
			}
		}
		$triggers = '';
		foreach ( (array) $wpdb->get_results( 'SHOW TRIGGERS', ARRAY_A ) as $trigger ) {
			if ( empty( $trigger['Trigger'] ) || empty( $trigger['Table'] ) || 0 !== strpos( (string) $trigger['Table'], $wpdb->base_prefix ) ) {
				continue;
			}
			$triggers .= 'DROP TRIGGER IF EXISTS `' . str_replace( '`', '``', $trigger['Trigger'] ) . "`;;\nCREATE TRIGGER `" . str_replace( '`', '``', $trigger['Trigger'] ) . '` ' . $trigger['Timing'] . ' ' . $trigger['Event']
				. ' ON `' . str_replace( '`', '``', $trigger['Table'] ) . '` FOR EACH ROW ' . $trigger['Statement'] . ";;\n";
		}
		return $sql . ( '' !== $triggers ? "DELIMITER ;;\n" . $triggers . "DELIMITER ;\n\n" : '' );
	}

	/**
	 * The types of the columns of a table.
	 *
	 * @param string $table Table.
	 * @return array Type by column.
	 */
	private static function column_types( $table ) {
		global $wpdb;
		$out = array();
		// phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- the name of a table of this database.
		foreach ( (array) $wpdb->get_results( 'SHOW COLUMNS FROM `' . str_replace( '`', '``', $table ) . '`', ARRAY_A ) as $column ) {
			if ( isset( $column['Field'], $column['Type'] ) ) {
				$out[ (string) $column['Field'] ] = strtolower( (string) $column['Type'] );
			}
		}
		return $out;
	}

	/**
	 * A value as it stands in an INSERT: numbers plain, binary content as hexadecimal digits,
	 * everything else as a quoted text.
	 *
	 * @param mixed  $value Value of a cell.
	 * @param string $type  Type of its column.
	 * @return string
	 */
	private static function value( $value, $type ) {
		if ( null === $value ) {
			return 'NULL';
		}
		$value = (string) $value;
		if ( preg_match( '/^(tinyint|smallint|mediumint|int|bigint|decimal|float|double)/', $type ) && preg_match( '/^-?\d+(\.\d+)?(e[+-]?\d+)?$/i', $value ) ) {
			return $value;
		}
		if ( preg_match( '/^(binary|varbinary|tinyblob|blob|mediumblob|longblob|bit|geometry|point|linestring|polygon)/', $type ) ) {
			return '' === $value ? "''" : '0x' . bin2hex( $value );
		}
		return self::quoted( $value );
	}

	/**
	 * A text in quotes, escaped by the database connection itself.
	 *
	 * @param mixed $value Text.
	 * @return string
	 */
	public static function quoted( $value ) {
		global $wpdb;
		if ( null === $value ) {
			return 'NULL';
		}
		return "'" . ( $wpdb->dbh instanceof mysqli ? mysqli_real_escape_string( $wpdb->dbh, (string) $value ) : addslashes( (string) $value ) ) . "'";
	}

	/**
	 * The backup under way, if it belongs to the connection in use.
	 *
	 * @return array|WP_Error
	 */
	private static function load() {
		self::prune();
		$state = get_option( self::OPTION, array() );
		if ( ! is_array( $state ) || empty( $state['id'] ) || (int) $state['slot'] !== (int) LHC_State::slot() || ! is_dir( (string) $state['dir'] ) ) {
			return new WP_Error( 'lhc_missing', __( 'No backup is under way.', 'lighthouse-connector' ) );
		}
		return $state;
	}

	/**
	 * Keeps the backup under way.
	 *
	 * @param array $state Backup.
	 */
	private static function save( array $state ) {
		update_option( self::OPTION, $state, false );
	}

	/**
	 * What Lighthouse learns about the backup under way.
	 *
	 * @param array $state Backup.
	 * @return array
	 */
	private static function status( array $state ) {
		global $wpdb;
		$part = $state['part'];
		if ( $part ) {
			unset( $part['path'] );
		}
		$status = $part ? 'part' : ( 'done' === $state['phase'] ? 'done' : 'working' );
		if ( ! $part && ! empty( $state['inc'] ) && 'files' === $state['phase'] && $state['list_pos'] >= 0 && empty( $state['listed'] ) ) {
			$status = 'list';
		}
		return array(
			'status'   => $status,
			'count'    => (int) $state['total'],
			'db_order' => isset( $state['order'] ) ? array_values( $state['order'] ) : array(),
			'phase'    => $state['phase'],
			'part'     => $part,
			'tables'   => is_array( $state['tables'] ) ? count( $state['tables'] ) : 0,
			'table'    => (int) $state['t'],
			'rows'     => (int) $state['rows'],
			'views'    => (int) $state['views'],
			'files'    => (int) $state['total'],
			'taken'    => (int) $state['taken'],
			'left_out' => (int) $state['left_out'],
			'log'      => array_values( $state['log'] ),
			// Facts of the site for restoring the backup by hand.
			'site'     => array(
				'home'    => home_url(),
				'siteurl' => site_url(),
				'prefix'  => $wpdb->prefix,
				'wp'      => get_bloginfo( 'version' ),
				'php'     => PHP_VERSION,
				'db'      => $wpdb->db_server_info(),
				'charset' => (string) $wpdb->charset,
				'collate' => (string) $wpdb->collate,
				'root'    => wp_normalize_path( (string) realpath( ABSPATH ) ),
				// Logins of the technical users of all connections; a copy of the site must not keep them.
				'tech'    => array_values( array_filter( array_map( fn( $id ) => get_userdata( $id ) ? get_userdata( $id )->user_login : '', LHC_Tech_User::ids() ) ) ),
			),
			// The steps of a backup would crowd the log; its start and its end are noted.
			'quiet'    => true,
		);
	}
}
