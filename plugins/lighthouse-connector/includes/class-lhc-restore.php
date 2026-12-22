<?php
/**
 * Restoring a backup onto this site: the archives arrive in pieces, then the files are unpacked
 * over the WordPress folder and the database is replaced by the dump, in steps with a time budget.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Commands restore.start, restore.put, restore.apply, restore.cancel.
 *
 * The connection of this site to Lighthouse survives the restore: its options and its technical
 * users are kept aside and put back as soon as the database is in, in the same request. What
 * the dump carries of another connection (keys, technical users) is removed.
 *
 * The state lives in a file in the folder of the restore, not in an option: while the dump runs,
 * the options table itself is dropped and written anew.
 */
class LHC_Restore {

	const STATE   = 'state.json';
	const TTL     = 21600;
	const BUDGET  = 8;
	const CHUNK   = 524288;
	const READ    = 1048576;
	const MAX_SQL = 67108864; // longest statement taken from a dump

	/**
	 * Start of the current step.
	 *
	 * @var float
	 */
	private static $started = 0.0;

	/**
	 * Archives a restore may consist of, with the entry each one carries.
	 */
	const ARCHIVES = array(
		'database' => 'database.sql',
		'files'    => '',
	);

	/**
	 * Name of the dump in a database archive made before the present name.
	 */
	const EARLIER_DUMP = 'datenbank.sql';

	/**
	 * The state of the restore in progress, or null.
	 *
	 * @return array|null
	 */
	public static function state() {
		$state = null;
		foreach ( self::dirs() as $dir ) {
			if ( is_file( $dir . '/' . self::STATE ) ) {
				// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_get_contents -- own folder.
				$state = json_decode( (string) file_get_contents( $dir . '/' . self::STATE ), true );
				break;
			}
		}
		if ( ! is_array( $state ) || empty( $state['id'] ) ) {
			return null;
		}
		if ( ! empty( $state['expires'] ) && $state['expires'] < time() ) {
			self::clear();
			return null;
		}
		return $state;
	}

	/**
	 * Marks the folders of restores of this site: several sites often share one temporary folder.
	 *
	 * @return string
	 */
	private static function site_key() {
		return substr( md5( wp_normalize_path( (string) realpath( ABSPATH ) ) ), 0, 12 );
	}

	/**
	 * The folders of restores on this site, in the temporary folder or wp-content.
	 *
	 * @return string[]
	 */
	private static function dirs() {
		$out = array();
		foreach ( array( get_temp_dir(), WP_CONTENT_DIR ) as $base ) {
			$base = trailingslashit( wp_normalize_path( $base ) );
			foreach ( (array) glob( $base . 'lhc-restore-' . self::site_key() . '-*', GLOB_ONLYDIR ) as $dir ) {
				$out[] = (string) $dir;
			}
		}
		return array_values( array_unique( $out ) );
	}

	/**
	 * Stores the state.
	 *
	 * @param array $state State.
	 */
	private static function save( array $state ) {
		if ( ! is_dir( $state['dir'] ) ) {
			return;
		}
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- own folder.
		file_put_contents( $state['dir'] . '/' . self::STATE, wp_json_encode( $state ), LOCK_EX );
	}

	/**
	 * Removes everything of a restore: its folder, the maintenance file and its state.
	 */
	public static function clear() {
		foreach ( self::dirs() as $dir ) {
			self::remove_dir( $dir );
		}
		self::maintenance( false );
	}

	/**
	 * Removes a restore whose time is up.
	 */
	public static function prune() {
		self::state();
	}

	/**
	 * Opens a restore: the folder the archives arrive in, and what is known about the backup.
	 *
	 * @param array $args prefix, home, root (of the backed-up site), database and files: size and sha256 or null.
	 * @return array|WP_Error
	 */
	public static function start( array $args ) {
		if ( ! class_exists( 'ZipArchive' ) ) {
			return new WP_Error( 'lhc_zip', __( 'The site cannot read archives: the ZIP extension of PHP is missing.', 'lighthouse-connector' ) );
		}
		$current = self::state();
		if ( $current && in_array( $current['status'], array( 'receiving', 'applying' ), true ) ) {
			return new WP_Error( 'lhc_busy', __( 'A restore is already in progress on this site.', 'lighthouse-connector' ) );
		}
		$backup  = get_option( 'lhc_backup', array() );
		$staging = LHC_Staging::state();
		if ( ( is_array( $backup ) && ! empty( $backup['id'] ) && isset( $backup['phase'] ) && 'done' !== $backup['phase'] ) || ( $staging && in_array( $staging['status'], array( 'building', 'deleting' ), true ) ) ) {
			return new WP_Error( 'lhc_busy', __( 'The site is busy with a backup or a staging copy; please try again later.', 'lighthouse-connector' ) );
		}
		self::clear();
		$archives = array();
		foreach ( array_keys( self::ARCHIVES ) as $name ) {
			if ( empty( $args[ $name ] ) || ! is_array( $args[ $name ] ) ) {
				continue;
			}
			$size = isset( $args[ $name ]['size'] ) ? (int) $args[ $name ]['size'] : 0;
			$hash = isset( $args[ $name ]['sha256'] ) ? strtolower( (string) $args[ $name ]['sha256'] ) : '';
			if ( $size <= 0 || ! preg_match( '/^[a-f0-9]{64}$/', $hash ) ) {
				return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
			}
			$archives[ $name ] = array(
				'size'   => $size,
				'sha256' => $hash,
				'have'   => 0,
				'done'   => false,
			);
		}
		if ( ! $archives ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		$prefix = isset( $args['prefix'] ) ? (string) $args['prefix'] : '';
		if ( ! preg_match( '/^[A-Za-z0-9_]{1,64}$/', $prefix ) ) {
			return new WP_Error( 'lhc_args', __( 'The table prefix of the backup is not readable.', 'lighthouse-connector' ) );
		}
		$free = function_exists( 'disk_free_space' ) ? (float) @disk_free_space( WP_CONTENT_DIR ) : 0.0; // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
		$need = array_sum( array_column( $archives, 'size' ) ) * 2.2;
		if ( $free > 0 && $free < $need ) {
			/* translators: 1: space needed, 2: space free */
			return new WP_Error( 'lhc_space', sprintf( __( 'Not enough disk space on the site: about %1$s needed, %2$s free.', 'lighthouse-connector' ), size_format( $need ), size_format( $free ) ) );
		}
		$base = trailingslashit( wp_normalize_path( get_temp_dir() ) );
		$root = trailingslashit( wp_normalize_path( (string) realpath( ABSPATH ) ) );
		if ( ! wp_is_writable( $base ) ) {
			$base = trailingslashit( wp_normalize_path( WP_CONTENT_DIR ) );
		}
		$dir = $base . 'lhc-restore-' . self::site_key() . '-' . strtolower( wp_generate_password( 32, false, false ) );
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_mkdir -- a folder only the web server reads.
		if ( ! mkdir( $dir, 0700 ) ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		file_put_contents( $dir . '/index.php', "<?php\n// Silence is golden.\n" ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
		file_put_contents( $dir . '/.htaccess', "Require all denied\n" ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
		global $wpdb;
		$state = array(
			'id'         => strtolower( wp_generate_password( 16, false, false ) ),
			'slot'       => LHC_State::slot(),
			'dir'        => $dir,
			'inside'     => 0 === strpos( $dir, $root ) ? substr( $dir, strlen( $root ) ) : '',
			'started'    => time(),
			'expires'    => time() + self::TTL,
			'status'     => 'receiving',
			'phase'      => 'receive',
			'archives'   => $archives,
			'from'       => array(
				'prefix' => $prefix,
				'home'   => isset( $args['home'] ) ? esc_url_raw( (string) $args['home'] ) : '',
				'root'   => isset( $args['root'] ) ? untrailingslashit( wp_normalize_path( (string) $args['root'] ) ) : '',
			),
			'to'         => array(
				'prefix'  => $wpdb->prefix,
				'home'    => untrailingslashit( home_url() ),
				'siteurl' => untrailingslashit( site_url() ),
				'root'    => untrailingslashit( $root ),
			),
			'entries'    => 0,
			'entry'      => 0,
			'files'      => 0,
			'skipped'    => 0,
			'sql_pos'    => 0,
			'sql_size'   => 0,
			'statements' => 0,
			'tables'     => 0,
			'terminator' => ';',
			'rewrite_i'  => 0,
			'rewrite_t'  => array(),
			'rewritten'  => 0,
			// Exact: what the backup does not hold is removed, files and tables.
			'exact'      => ! empty( $args['exact'] ),
			// Test copy: search engines and every outgoing e-mail are turned off.
			'testcopy'   => ! empty( $args['testcopy'] ),
			'tables_had' => array(),
			'created'    => array(),
			'prune_pos'  => -1,
			'removed'    => 0,
			'dropped'    => 0,
			// Files of the site the backup does not hold, counted when they stay; -1: not counted.
			'extra'      => -1,
			'cursor'     => null,
			'offset'     => 0,
			'log'        => array(),
			'error'      => '',
		);
		self::save( $state );
		return array(
			'id'      => $state['id'],
			'message' => __( 'Restore prepared; the archives follow.', 'lighthouse-connector' ),
		);
	}

	/**
	 * Takes one piece of an archive.
	 *
	 * @param array $args id, archive, offset, data (base64), last.
	 * @return array|WP_Error
	 */
	public static function put( array $args ) {
		$state = self::state();
		if ( ! $state || 'receiving' !== $state['status'] || ! isset( $args['id'] ) || (string) $args['id'] !== $state['id'] ) {
			return new WP_Error( 'lhc_state', __( 'No restore is waiting for archives.', 'lighthouse-connector' ) );
		}
		$name   = isset( $args['archive'] ) ? (string) $args['archive'] : '';
		$offset = isset( $args['offset'] ) ? (int) $args['offset'] : -1;
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode -- binary content of a JSON command.
		$data = isset( $args['data'] ) && is_string( $args['data'] ) ? base64_decode( $args['data'], true ) : false;
		if ( ! isset( $state['archives'][ $name ] ) || $offset < 0 || false === $data || strlen( $data ) > 2 * self::CHUNK ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		$archive = &$state['archives'][ $name ];
		if ( $archive['done'] ) {
			return new WP_Error( 'lhc_state', __( 'This archive has already arrived.', 'lighthouse-connector' ) );
		}
		$path = $state['dir'] . '/' . $name . '.zip';
		clearstatcache( true, $path );
		$have = is_file( $path ) ? (int) filesize( $path ) : 0;
		if ( 0 === $offset ) {
			$have = 0;
		}
		if ( $offset !== $have || $offset + strlen( $data ) > $archive['size'] ) {
			return new WP_Error( 'lhc_state', __( 'The pieces of the file did not arrive in order.', 'lighthouse-connector' ) );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- pieces are appended to a local file.
		$handle = fopen( $path, 0 === $offset ? 'wb' : 'ab' );
		if ( ! $handle || strlen( $data ) !== (int) fwrite( $handle, $data ) ) {
			if ( $handle ) {
				fclose( $handle );
			}
			return new WP_Error( 'lhc_rejected', __( 'The archive cannot be written here.', 'lighthouse-connector' ) );
		}
		fclose( $handle );
		// phpcs:enable
		$archive['have'] = $offset + strlen( $data );
		if ( empty( $args['last'] ) ) {
			self::save( $state );
			return array(
				'received' => $archive['have'],
				'quiet'    => true,
			);
		}
		clearstatcache( true, $path );
		if ( (int) filesize( $path ) !== $archive['size'] || ! hash_equals( $archive['sha256'], (string) hash_file( 'sha256', $path ) ) ) {
			return new WP_Error( 'lhc_signature', __( 'The archive did not arrive unchanged.', 'lighthouse-connector' ) );
		}
		$archive['done'] = true;
		unset( $archive );
		$all = true;
		foreach ( $state['archives'] as $a ) {
			$all = $all && $a['done'];
		}
		if ( $all ) {
			$state['status'] = 'applying';
			$state['phase']  = 'prepare';
		}
		self::save( $state );
		return array(
			'received' => $state['archives'][ $name ]['have'],
			'complete' => $all,
			/* translators: %s: name of an archive */
			'message'  => sprintf( __( 'Archive received: %s', 'lighthouse-connector' ), $name ),
		);
	}

	/**
	 * Does a step of the restore and reports where it stands.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	public static function apply( array $args ) {
		self::$started = microtime( true );
		if ( function_exists( 'set_time_limit' ) ) {
			@set_time_limit( 180 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
		}
		$state = self::state();
		if ( ! $state || ! isset( $args['id'] ) || (string) $args['id'] !== $state['id'] ) {
			return new WP_Error( 'lhc_state', __( 'No restore is in progress.', 'lighthouse-connector' ) );
		}
		if ( 'applying' !== $state['status'] ) {
			return self::progress( $state );
		}
		try {
			while ( 'applying' === $state['status'] && ! self::out_of_time() ) {
				$result = self::work( $state );
				if ( true !== $result ) {
					return self::fail( $state, (string) $result );
				}
			}
		} catch ( Throwable $e ) {
			return self::fail( $state, sprintf( __( 'Cancelled: %s', 'lighthouse-connector' ), $e->getMessage() ) );
		}
		self::save( $state );
		return self::progress( $state );
	}

	/**
	 * Gives up a restore that has not finished; the site keeps what was written so far.
	 *
	 * @return array
	 */
	public static function cancel() {
		$state = self::state();
		if ( $state && 'applying' === $state['status'] && 'prepare' !== $state['phase'] ) {
			// Half a restore is not a site; the maintenance page stays until someone looks.
			$state['status'] = 'failed';
			$state['error']  = __( 'Cancelled while applying; the site may be incomplete.', 'lighthouse-connector' );
			self::drop_archives( $state );
			self::save( $state );
			return self::progress( $state );
		}
		self::clear();
		return array( 'message' => __( 'Restore cancelled.', 'lighthouse-connector' ) );
	}

	/**
	 * Whether the current step should end.
	 *
	 * @return bool
	 */
	private static function out_of_time() {
		return microtime( true ) - self::$started > (float) apply_filters( 'lhc_restore_budget', self::BUDGET );
	}

	/**
	 * What the site reports about the restore.
	 *
	 * @param array $state State.
	 * @return array
	 */
	private static function progress( array $state ) {
		$texts = array(
			'receive' => __( 'Receiving the archives', 'lighthouse-connector' ),
			'prepare' => __( 'Preparing the site', 'lighthouse-connector' ),
			'files'   => sprintf( __( 'Files: %1$d of %2$d', 'lighthouse-connector' ), $state['entry'], $state['entries'] ),
			'prune'   => sprintf( __( 'Removing files the backup does not hold: %d so far', 'lighthouse-connector' ), $state['removed'] ),
			'unpack'  => __( 'Unpacking the database dump', 'lighthouse-connector' ),
			'db'      => sprintf( __( 'Database: %1$s of %2$s, %3$d tables', 'lighthouse-connector' ), size_format( $state['sql_pos'] ), size_format( $state['sql_size'] ), $state['tables'] ),
			'rewrite' => sprintf( __( 'Addresses: table %1$d of %2$d', 'lighthouse-connector' ), $state['rewrite_i'], count( $state['rewrite_t'] ) ),
			'finish'  => __( 'Finishing', 'lighthouse-connector' ),
			'done'    => __( 'Restore complete', 'lighthouse-connector' ),
		);
		return array(
			'id'         => $state['id'],
			'status'     => $state['status'],
			'phase'      => $state['phase'],
			'text'       => 'failed' === $state['status'] ? $state['error'] : ( isset( $texts[ $state['phase'] ] ) ? $texts[ $state['phase'] ] : $state['phase'] ),
			'files'      => $state['files'],
			'skipped'    => $state['skipped'],
			'tables'     => $state['tables'],
			'statements' => $state['statements'],
			'rewritten'  => $state['rewritten'],
			'removed'    => isset( $state['removed'] ) ? $state['removed'] : 0,
			'dropped'    => isset( $state['dropped'] ) ? $state['dropped'] : 0,
			'extra'      => isset( $state['extra'] ) ? $state['extra'] : -1,
			'log'        => array_values( $state['log'] ),
			'error'      => $state['error'],
			'quiet'      => 'done' !== $state['status'] && 'failed' !== $state['status'],
		);
	}

	/**
	 * Ends a restore with an error.
	 *
	 * @param array  $state   State.
	 * @param string $message Error.
	 * @return array
	 */
	private static function fail( array $state, $message ) {
		$state['status'] = 'failed';
		$state['error']  = $message;
		self::drop_archives( $state );
		if ( 'prepare' === $state['phase'] || 'receive' === $state['phase'] ) {
			// Nothing of the site was touched yet.
			self::maintenance( false );
		}
		self::save( $state );
		LHC_State::log( 'restore', '', false, $message );
		return self::progress( $state );
	}

	/**
	 * Does work in the current phase until it is over or the time is up.
	 *
	 * @param array $state State.
	 * @return true|string Error.
	 */
	private static function work( array &$state ) {
		switch ( $state['phase'] ) {
			case 'prepare':
				return self::prepare( $state );
			case 'files':
				return self::unpack_files( $state );
			case 'prune':
				return self::prune_files( $state );
			case 'unpack':
				return self::unpack_sql( $state );
			case 'db':
				return self::import( $state );
			case 'rewrite':
				return self::rewrite( $state );
			case 'finish':
				return self::finish( $state );
		}
		return __( 'The restore is in an unknown state.', 'lighthouse-connector' );
	}

	/* ------------------------------------------------------------------ prepare */

	/**
	 * Keeps the connection of this site aside and closes the site for visitors.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function prepare( array &$state ) {
		global $wpdb;
		$rows = $wpdb->get_results( "SELECT option_name, option_value, autoload FROM {$wpdb->options} WHERE option_name LIKE 'lhc\\_%'", ARRAY_A );
		if ( '' !== $wpdb->last_error ) {
			return sprintf( __( 'The connection could not be kept aside: %s', 'lighthouse-connector' ), $wpdb->last_error );
		}
		$kept = array();
		foreach ( (array) $rows as $row ) {
			$kept[] = $row;
		}
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- own folder.
		if ( false === file_put_contents( $state['dir'] . '/connection.json', wp_json_encode( $kept ) ) ) {
			return __( 'The connection could not be kept aside.', 'lighthouse-connector' );
		}
		if ( ! self::maintenance( true ) ) {
			return __( 'The maintenance file could not be written.', 'lighthouse-connector' );
		}
		LHC_State::log( 'restore', '', true, __( 'Restore started; the site is closed for visitors meanwhile', 'lighthouse-connector' ) );
		if ( $state['exact'] ) {
			$state['tables_had'] = self::own_tables( $state['to']['prefix'] );
		}
		$state['phase'] = isset( $state['archives']['files'] ) ? 'files' : ( isset( $state['archives']['database'] ) ? 'unpack' : 'finish' );
		return true;
	}

	/**
	 * Writes or removes the maintenance file. Requests of the connector pass it.
	 *
	 * @param bool $on Whether the site is closed.
	 * @return bool
	 */
	private static function maintenance( $on ) {
		$path = ABSPATH . '.maintenance';
		if ( ! $on ) {
			// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_get_contents -- small file.
			if ( is_file( $path ) && false !== strpos( (string) file_get_contents( $path ), 'Lighthouse' ) ) {
				wp_delete_file( $path );
			}
			return true;
		}
		$code = "<?php\n// Lighthouse: a restore is in progress. The connector itself keeps working.\n"
			. "\$lhc_uri = isset( \$_SERVER['REQUEST_URI'] ) ? (string) \$_SERVER['REQUEST_URI'] : '';\n"
			. "\$upgrading = ( false !== stripos( \$lhc_uri, 'lighthouse/v1' ) || false !== stripos( \$lhc_uri, 'lighthouse%2Fv1' ) ) ? 0 : time();\n";
		return false !== file_put_contents( $path, $code ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
	}

	/* ------------------------------------------------------------------ files */

	/**
	 * Unpacks the files archive over the WordPress folder.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function unpack_files( array &$state ) {
		$zip = new ZipArchive();
		if ( true !== $zip->open( $state['dir'] . '/files.zip' ) ) {
			return __( 'The files archive cannot be opened.', 'lighthouse-connector' );
		}
		$root = trailingslashit( $state['to']['root'] );
		if ( ! $state['entries'] ) {
			$state['entries'] = $zip->numFiles;
		}
		$keep = self::kept_paths( $state );
		while ( $state['entry'] < $zip->numFiles && ! self::out_of_time() ) {
			$i    = $state['entry'];
			$name = (string) $zip->getNameIndex( $i );
			++$state['entry'];
			$rel = self::safe_name( $name );
			if ( null === $rel ) {
				++$state['skipped'];
				continue;
			}
			$skip = false;
			foreach ( $keep as $path ) {
				if ( $rel === $path || 0 === strpos( $rel . '/', $path . '/' ) ) {
					$skip = true;
					break;
				}
			}
			if ( $skip ) {
				++$state['skipped'];
				continue;
			}
			$full = $root . $rel;
			if ( '/' === substr( $name, -1 ) ) {
				if ( ! is_dir( $full ) && ! wp_mkdir_p( $full ) ) {
					$zip->close();
					return sprintf( __( 'The folder %s could not be created.', 'lighthouse-connector' ), $rel );
				}
				continue;
			}
			$parent = dirname( $full );
			if ( ! is_dir( $parent ) && ! wp_mkdir_p( $parent ) ) {
				$zip->close();
				return sprintf( __( 'The folder %s could not be created.', 'lighthouse-connector' ), dirname( $rel ) );
			}
			$in = $zip->getStream( $name );
			if ( ! $in ) {
				$zip->close();
				return sprintf( __( 'The file %s could not be read from the archive.', 'lighthouse-connector' ), $rel );
			}
			$part = $parent . '/.lhc-part-' . substr( md5( $rel ), 0, 16 );
			// phpcs:disable WordPress.WP.AlternativeFunctions -- streamed into a local file.
			$out = fopen( $part, 'wb' );
			if ( ! $out ) {
				fclose( $in );
				$zip->close();
				return sprintf( __( 'The file %s cannot be written.', 'lighthouse-connector' ), $rel );
			}
			$ok = false !== stream_copy_to_stream( $in, $out );
			fclose( $in );
			fclose( $out );
			if ( ! $ok ) {
				wp_delete_file( $part );
				$zip->close();
				return sprintf( __( 'The file %s cannot be written.', 'lighthouse-connector' ), $rel );
			}
			$existed = is_file( $full );
			$attr    = 0;
			$zip->getExternalAttributesIndex( $i, $opsys, $attr );
			$mode = $existed ? ( fileperms( $full ) & 0777 ) : ( ( $attr >> 16 ) & 0777 );
			if ( ! $mode ) {
				$mode = defined( 'FS_CHMOD_FILE' ) ? FS_CHMOD_FILE : 0644;
			}
			chmod( $part, $mode );
			if ( is_dir( $full ) ) {
				wp_delete_file( $part );
				$zip->close();
				return sprintf( __( 'The file %s is a folder on this site.', 'lighthouse-connector' ), $rel );
			}
			if ( ! rename( $part, $full ) ) {
				wp_delete_file( $part );
				$zip->close();
				return sprintf( __( 'The file %s cannot be written.', 'lighthouse-connector' ), $rel );
			}
			// phpcs:enable
			++$state['files'];
		}
		$zip->close();
		if ( $state['entry'] >= $state['entries'] ) {
			if ( function_exists( 'opcache_reset' ) ) {
				@opcache_reset(); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
			}
			if ( ! $state['exact'] ) {
				self::count_extra( $state );
			}
			$state['phase'] = $state['exact'] ? 'prune' : ( isset( $state['archives']['database'] ) ? 'unpack' : 'finish' );
		}
		return true;
	}

	/**
	 * Counts the files of the site that the files archive does not hold and that therefore stay.
	 * The count is given up when the time of the step runs out.
	 *
	 * @param array $state State.
	 */
	private static function count_extra( array &$state ) {
		$root = trailingslashit( $state['to']['root'] );
		$keep = self::kept_paths( $state );
		$held = self::archive_names( $state );
		if ( null === $held ) {
			return;
		}
		$count = 0;
		$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $root, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::LEAVES_ONLY, RecursiveIteratorIterator::CATCH_GET_CHILD );
		foreach ( $items as $item ) {
			if ( self::out_of_time() ) {
				return;
			}
			$rel = substr( wp_normalize_path( $item->getPathname() ), strlen( $root ) );
			if ( $item->isLink() || ! $item->isFile() || isset( $held[ $rel ] ) || self::is_kept( $rel, $keep ) ) {
				continue;
			}
			++$count;
		}
		$state['extra'] = $count;
	}

	/**
	 * Paths of the site that a restore leaves as they are.
	 *
	 * @param array $state State.
	 * @return string[]
	 */
	private static function kept_paths( array $state ) {
		$root = trailingslashit( $state['to']['root'] );
		$keep = array( 'wp-config.php', '.htaccess', 'RESTORE.txt', 'WIEDERHERSTELLEN.txt', 'lighthouse-backup.json', '.maintenance', '.lighthouse-staging.json' );
		// What a backup leaves out stays as it is: caches, the temporary folders of updates, a staging copy.
		foreach ( LHC_Backup::SKIPPED as $skipped ) {
			$keep[] = $skipped;
		}
		$staging = LHC_Staging::state();
		if ( $staging && ! empty( $staging['dir'] ) && 0 === strpos( wp_normalize_path( (string) $staging['dir'] ), $root ) ) {
			$keep[] = substr( wp_normalize_path( (string) $staging['dir'] ), strlen( $root ) );
		}
		// Drop-ins belong to the server the site runs on, not to its content.
		$content = wp_normalize_path( WP_CONTENT_DIR );
		if ( 0 === strpos( $content, $root ) ) {
			foreach ( array( 'object-cache.php', 'advanced-cache.php', 'db.php', 'db-error.php', 'sunrise.php', 'fatal-error-handler.php', 'maintenance.php', 'php-error.php' ) as $dropin ) {
				$keep[] = substr( $content, strlen( $root ) ) . '/' . $dropin;
			}
		}
		$own = wp_normalize_path( dirname( LHC_FILE ) );
		if ( 0 === strpos( $own, $root ) ) {
			$keep[] = substr( $own, strlen( $root ) );
		}
		$loader = wp_normalize_path( LHC_Proxy::loader_path() );
		if ( 0 === strpos( $loader, $root ) ) {
			$keep[] = substr( $loader, strlen( $root ) );
		}
		if ( '' !== $state['inside'] ) {
			$keep[] = $state['inside'];
		}
		return $keep;
	}

	/**
	 * The name of an archive entry as a path inside the WordPress folder, or null for one that
	 * must not be written.
	 *
	 * @param string $name Entry name.
	 * @return string|null
	 */
	private static function safe_name( $name ) {
		$name = str_replace( '\\', '/', $name );
		if ( '' === $name || false !== strpos( $name, "\0" ) || '/' === $name[0] || preg_match( '#^[A-Za-z]:#', $name ) ) {
			return null;
		}
		$rel = rtrim( $name, '/' );
		foreach ( explode( '/', $rel ) as $part ) {
			if ( '' === $part || '.' === $part || '..' === $part ) {
				return null;
			}
		}
		// Temporary files of a connector are never part of a site.
		if ( LHC_Temp::is_path( $rel ) ) {
			return null;
		}
		return $rel;
	}

	/* ------------------------------------------------------------------ database */

	/**
	 * Takes the dump out of its archive into the folder of the restore.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function unpack_sql( array &$state ) {
		$target = $state['dir'] . '/database.sql';
		if ( ! $state['sql_size'] ) {
			$zip = new ZipArchive();
			if ( true !== $zip->open( $state['dir'] . '/database.zip' ) ) {
				return __( 'The database archive cannot be opened.', 'lighthouse-connector' );
			}
			$entry = self::ARCHIVES['database'];
			$stat  = $zip->statName( $entry );
			if ( ! $stat ) {
				$entry = self::EARLIER_DUMP;
				$stat  = $zip->statName( $entry );
			}
			if ( ! $stat ) {
				$zip->close();
				return __( 'The database archive carries no dump.', 'lighthouse-connector' );
			}
			$in = $zip->getStream( $entry );
			if ( ! $in ) {
				$zip->close();
				return __( 'The database archive cannot be read.', 'lighthouse-connector' );
			}
			// phpcs:disable WordPress.WP.AlternativeFunctions -- streamed into a local file.
			$out = fopen( $target, 'wb' );
			$ok  = $out && false !== stream_copy_to_stream( $in, $out );
			fclose( $in );
			if ( $out ) {
				fclose( $out );
			}
			// phpcs:enable
			$zip->close();
			clearstatcache( true, $target );
			if ( ! $ok || (int) filesize( $target ) !== (int) $stat['size'] ) {
				return __( 'The dump could not be unpacked.', 'lighthouse-connector' );
			}
			$state['sql_size'] = (int) $stat['size'];
			$state['sql_pos']  = 0;
		}
		$state['phase'] = 'db';
		return true;
	}

	/**
	 * Runs the statements of the dump, from where the last step stopped.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function import( array &$state ) {
		global $wpdb;
		// phpcs:disable WordPress.WP.AlternativeFunctions -- the dump is read from a local file.
		$handle = fopen( $state['dir'] . '/database.sql', 'rb' );
		if ( ! $handle ) {
			return __( 'The dump cannot be read.', 'lighthouse-connector' );
		}
		fseek( $handle, $state['sql_pos'] );
		// Each step is a connection of its own: the session settings of the dump are set again.
		$wpdb->query( 'SET FOREIGN_KEY_CHECKS=0' );
		$wpdb->query( "SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'" );
		$wpdb->query( "SET time_zone='+00:00'" );
		$suppress  = $wpdb->suppress_errors( true );
		$statement = '';
		$from      = $state['from']['prefix'];
		$to        = $state['to']['prefix'];
		$hold      = false; // between a DROP TABLE and the CREATE TABLE that follows, the step does not end
		$options   = $to . 'options';
		while ( $hold || ! self::out_of_time() ) {
			$line = fgets( $handle );
			if ( false === $line ) {
				$rest = rtrim( $statement );
				if ( '' !== $rest && substr( $rest, -strlen( $state['terminator'] ) ) === $state['terminator'] ) {
					// The last statement without a line break after it.
					$line      = "\n";
					$statement = $rest;
				} else {
					fclose( $handle );
					$wpdb->suppress_errors( $suppress );
					if ( '' !== $rest ) {
						return __( 'The dump ends in the middle of a statement.', 'lighthouse-connector' );
					}
					$state['sql_pos'] = $state['sql_size'];
					return self::after_import( $state );
				}
			}
			if ( '' === $statement ) {
				$trimmed = trim( $line );
				if ( '' === $trimmed || 0 === strpos( $trimmed, '-- ' ) || '--' === $trimmed || ( 0 === strpos( $trimmed, '/*' ) && '*/' === substr( $trimmed, -2 ) ) ) {
					$state['sql_pos'] = (int) ftell( $handle );
					continue;
				}
				if ( preg_match( '/^DELIMITER\s+(\S+)$/', $trimmed, $m ) ) {
					$state['terminator'] = $m[1];
					$state['sql_pos']    = (int) ftell( $handle );
					continue;
				}
			}
			$statement .= $line;
			if ( strlen( $statement ) > self::MAX_SQL ) {
				fclose( $handle );
				$wpdb->suppress_errors( $suppress );
				return __( 'A statement of the dump is too long.', 'lighthouse-connector' );
			}
			$end = $state['terminator'] . "\n";
			if ( substr( $statement, -strlen( $end ) ) !== $end && substr( $statement, -strlen( $state['terminator'] ) - 2 ) !== $state['terminator'] . "\r\n" ) {
				continue;
			}
			$sql = substr( rtrim( $statement ), 0, -strlen( $state['terminator'] ) );
			if ( $from !== $to ) {
				$sql = self::retarget( $sql, $from, $to );
			}
			if ( false === $wpdb->query( $sql ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- a statement of the dump.
				$error = $wpdb->last_error;
				fclose( $handle );
				$wpdb->suppress_errors( $suppress );
				/* translators: 1: start of the statement, 2: error of the database */
				return sprintf( __( 'The database refused a statement (%1$s): %2$s', 'lighthouse-connector' ), substr( preg_replace( '/\s+/', ' ', $sql ), 0, 60 ), $error );
			}
			++$state['statements'];
			// The options table is taken in one step: a request between its statements would find
			// the site without its plugins and its connection.
			$table = self::table_of( $sql );
			if ( '' !== $table ) {
				$state['current'] = $table;
			}
			$hold = 0 === stripos( $sql, 'DROP TABLE' ) || ( isset( $state['current'] ) && $options === $state['current'] && ! self::next_is_other_table( $handle, $options ) );
			if ( 0 === stripos( $sql, 'CREATE TABLE' ) ) {
				++$state['tables'];
			}
			if ( preg_match( '/^CREATE\s+(?:OR\s+REPLACE\s+)?(?:ALGORITHM\s*=\s*\w+\s+)?(?:SQL\s+SECURITY\s+\w+\s+)?(?:TABLE|VIEW)\s+(?:IF\s+NOT\s+EXISTS\s+)?`([^`]+)`/i', ltrim( $sql ), $m ) && ! in_array( $m[1], $state['created'], true ) ) {
				$state['created'][] = $m[1];
			}
			$statement        = '';
			$state['sql_pos'] = (int) ftell( $handle );
		}
		fclose( $handle );
		// phpcs:enable
		$wpdb->suppress_errors( $suppress );
		// Between two steps the site answers with its own connection, whatever the dump brought so far.
		$back = self::connection_back( $state );
		return true === $back ? true : $back;
	}

	/**
	 * The table a statement of the dump works on, or an empty string.
	 *
	 * @param string $sql Statement.
	 * @return string
	 */
	private static function table_of( $sql ) {
		if ( preg_match( '/^\s*(?:DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?|CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?|INSERT\s+INTO\s+|LOCK\s+TABLES\s+|ALTER\s+TABLE\s+)`([^`]+)`/i', $sql, $m ) ) {
			return $m[1];
		}
		return '';
	}

	/**
	 * Whether the next statement of the dump is about another table than the given one; the file
	 * position stays where it was.
	 *
	 * @param resource $handle Dump.
	 * @param string   $table  Table.
	 * @return bool
	 */
	private static function next_is_other_table( $handle, $table ) {
		$pos  = ftell( $handle );
		$next = '';
		// phpcs:disable WordPress.WP.AlternativeFunctions -- reading ahead in the own file.
		while ( false !== ( $line = fgets( $handle ) ) ) {
			$trim = trim( $line );
			if ( '' === $trim || 0 === strpos( $trim, '--' ) || ( 0 === strpos( $trim, '/*' ) && '*/' === substr( $trim, -2 ) ) ) {
				continue;
			}
			$next = $trim;
			break;
		}
		fseek( $handle, $pos );
		// phpcs:enable
		if ( '' === $next ) {
			return true;
		}
		$name = self::table_of( $next );
		return '' === $name || $name !== $table;
	}

	/**
	 * Puts the connection of this site back into its options table and keeps the connector active:
	 * the rows of another connection that a dump brings go, the rows kept aside come back.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function connection_back( array $state ) {
		global $wpdb;
		$opt = $state['to']['prefix'] . 'options';
		if ( ! $wpdb->get_var( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $opt ) ) ) ) {
			return true;
		}
		$wpdb->query( "DELETE FROM `{$opt}` WHERE option_name LIKE 'lhc\\_%' OR option_name LIKE '\\_transient\\_lhc\\_%' OR option_name LIKE '\\_transient\\_timeout\\_lhc\\_%' OR option_name LIKE '\\_site\\_transient\\_lhc\\_%' OR option_name LIKE '\\_site\\_transient\\_timeout\\_lhc\\_%'" ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_get_contents -- own folder.
		$kept = json_decode( (string) file_get_contents( $state['dir'] . '/connection.json' ), true );
		foreach ( is_array( $kept ) ? $kept : array() as $row ) {
			if ( ! isset( $row['option_name'], $row['option_value'] ) ) {
				continue;
			}
			$wpdb->query( $wpdb->prepare( "INSERT INTO `{$opt}` (option_name, option_value, autoload) VALUES (%s, %s, %s)", $row['option_name'], $row['option_value'], isset( $row['autoload'] ) ? $row['autoload'] : 'off' ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		}
		if ( '' !== $wpdb->last_error ) {
			return sprintf( __( 'The connection could not be put back: %s', 'lighthouse-connector' ), $wpdb->last_error );
		}
		// The connector stays active, whatever the dump says about the plugins.
		$own    = plugin_basename( LHC_FILE );
		$active = maybe_unserialize( (string) $wpdb->get_var( "SELECT option_value FROM `{$opt}` WHERE option_name = 'active_plugins'" ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		if ( ! is_array( $active ) ) {
			$active = array();
		}
		if ( ! in_array( $own, $active, true ) ) {
			$active[] = $own;
			$wpdb->query( "DELETE FROM `{$opt}` WHERE option_name = 'active_plugins'" ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
			$wpdb->query( $wpdb->prepare( "INSERT INTO `{$opt}` (option_name, option_value, autoload) VALUES ('active_plugins', %s, 'on')", serialize( array_values( $active ) ) ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared, WordPress.PHP.DiscouragedPHPFunctions.serialize_serialize
		}
		wp_cache_flush();
		return true;
	}

	/**
	 * Moves the table names of a statement from the prefix of the backup to the one of this site.
	 *
	 * @param string $sql  Statement.
	 * @param string $from Prefix of the backup.
	 * @param string $to   Prefix of this site.
	 * @return string
	 */
	public static function retarget( $sql, $from, $to ) {
		$pattern = '/`' . preg_quote( $from, '/' ) . '(?=[A-Za-z0-9_]*`)/';
		if ( 0 === stripos( $sql, 'INSERT INTO' ) ) {
			// Only the head names a table; the values may contain anything.
			$break = strpos( $sql, "\n" );
			$head  = false === $break ? $sql : substr( $sql, 0, $break );
			$rest  = false === $break ? '' : substr( $sql, $break );
			$head  = preg_replace( $pattern, '`' . $to, $head, 1 );
			return $head . $rest;
		}
		return (string) preg_replace( $pattern, '`' . $to, $sql );
	}

	/**
	 * Right after the last statement: the connection of this site returns, what the dump brought
	 * of another connection goes, and the site keeps its addresses.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function after_import( array &$state ) {
		global $wpdb;
		wp_cache_flush();
		$from = $state['from']['prefix'];
		$to   = $state['to']['prefix'];
		$opt  = $to . 'options';
		$meta = $to . 'usermeta';
		$usr  = $to . 'users';
		if ( $from !== $to ) {
			$wpdb->query( $wpdb->prepare( "UPDATE `{$opt}` SET option_name = %s WHERE option_name = %s", $to . 'user_roles', $from . 'user_roles' ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
			$wpdb->query( $wpdb->prepare( "UPDATE `{$meta}` SET meta_key = CONCAT(%s, SUBSTRING(meta_key, %d)) WHERE meta_key LIKE %s", $to, strlen( $from ) + 1, $wpdb->esc_like( $from ) . '%' ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		}
		// The connection of the backed-up site goes, the one of this site comes back.
		$back = self::connection_back( $state );
		if ( true !== $back ) {
			return $back;
		}
		// Technical users of the backed-up site go; this site gets its own again.
		$wpdb->query( "DELETE FROM `{$usr}` WHERE ID IN (SELECT user_id FROM `{$meta}` WHERE meta_key = 'lhc_tech_user')" ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		$wpdb->query( "DELETE FROM `{$meta}` WHERE meta_key = 'lhc_tech_user' OR user_id NOT IN (SELECT ID FROM `{$usr}`)" ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		// The addresses of this site stay its own.
		$wpdb->query( $wpdb->prepare( "UPDATE `{$opt}` SET option_value = %s WHERE option_name = 'home'", $state['to']['home'] ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		$wpdb->query( $wpdb->prepare( "UPDATE `{$opt}` SET option_value = %s WHERE option_name = 'siteurl'", $state['to']['siteurl'] ) ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		$wpdb->query( "DELETE FROM `{$opt}` WHERE option_name = 'rewrite_rules'" ); // phpcs:ignore WordPress.DB.PreparedSQL.InterpolatedNotPrepared
		wp_cache_flush();
		foreach ( LHC_State::slots() as $slot ) {
			$made = LHC_State::in_slot(
				$slot,
				function () {
					return LHC_State::is_paired() && LHC_State::has_cap( 'login' ) ? LHC_Tech_User::ensure() : 0;
				}
			);
			if ( is_wp_error( $made ) ) {
				return sprintf( __( 'The technical user could not be created again: %s', 'lighthouse-connector' ), $made->get_error_message() );
			}
		}
		if ( $state['exact'] ) {
			$dropped = self::drop_extra_tables( $state );
			if ( true !== $dropped ) {
				return $dropped;
			}
		}
		if ( $state['testcopy'] ) {
			update_option( 'blog_public', '0' );
			LHC_Features::set( array( 'mail_all' => true ) );
			$state['log'][] = __( 'Test copy: search engines are asked to stay away, no e-mails are sent', 'lighthouse-connector' );
		}
		wp_delete_file( $state['dir'] . '/database.sql' );
		$state['phase']     = 'rewrite';
		$state['rewrite_t'] = self::needs_rewrite( $state ) ? LHC_Staging::live_tables()['tables'] : array();
		return true;
	}

	/**
	 * Whether addresses or paths of the backed-up site differ from this site's.
	 *
	 * @param array $state State.
	 * @return bool
	 */
	private static function needs_rewrite( array $state ) {
		$from_home = untrailingslashit( (string) $state['from']['home'] );
		$from_root = (string) $state['from']['root'];
		return ( '' !== $from_home && strtolower( $from_home ) !== strtolower( $state['to']['home'] ) ) || ( '' !== $from_root && $from_root !== $state['to']['root'] );
	}

	/**
	 * One step of rewriting addresses for another task (moving the site to a new address), with
	 * the same state keys and time budget as a restore.
	 *
	 * @param array $state State with from, to, rewrite_t, rewrite_i, cursor, offset, rewritten.
	 * @return true|string
	 */
	public static function rewrite_step( array &$state ) {
		self::$started = microtime( true );
		return self::rewrite( $state );
	}

	/**
	 * Replaces the addresses and paths of the backed-up site in the tables, row by row.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function rewrite( array &$state ) {
		global $wpdb;
		$tables = $state['rewrite_t'];
		if ( $state['rewrite_i'] >= count( $tables ) ) {
			$state['phase'] = 'finish';
			return true;
		}
		LHC_Staging::use_custom_pairs( LHC_Staging::pairs_between( $state['from']['home'], $state['from']['root'], $state['to']['home'], $state['to']['root'] ) );
		$table = $tables[ $state['rewrite_i'] ];
		if ( null === $state['cursor'] && 0 === $state['offset'] ) {
			$state['key']  = LHC_Staging::row_key( $table );
			$state['rows'] = LHC_Staging::rows_per_read( $table );
			$state['text'] = self::text_columns( $table );
			if ( ! $state['text'] || ! $state['key'] ) {
				// Without text there is nothing to replace; without a key a row cannot be addressed safely.
				++$state['rewrite_i'];
				return true;
			}
		}
		$key     = (array) $state['key'];
		$columns = '`' . implode( '`,`', array_map( 'esc_sql', $key ) ) . '`';
		$limit   = max( 1, (int) $state['rows'] );
		while ( ! self::out_of_time() ) {
			$where = '';
			if ( is_array( $state['cursor'] ) ) {
				$marks = implode( ',', array_fill( 0, count( $key ), '%s' ) );
				$where = $wpdb->prepare( ' WHERE (' . $columns . ') > (' . $marks . ')', array_map( 'strval', $state['cursor'] ) ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			}
			$rows = $wpdb->get_results( 'SELECT * FROM `' . esc_sql( $table ) . '`' . $where . ' ORDER BY ' . $columns . ' LIMIT ' . $limit, ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			if ( '' !== $wpdb->last_error ) {
				return sprintf( __( 'The table %1$s could not be read: %2$s', 'lighthouse-connector' ), $table, $wpdb->last_error );
			}
			if ( ! $rows ) {
				++$state['rewrite_i'];
				$state['cursor'] = null;
				$state['offset'] = 0;
				return true;
			}
			foreach ( $rows as $row ) {
				$changes = array();
				foreach ( (array) $state['text'] as $column ) {
					if ( ! isset( $row[ $column ] ) || ( $table === $wpdb->posts && 'guid' === $column ) ) {
						continue;
					}
					$new = LHC_Staging::replace( (string) $row[ $column ] );
					if ( $new !== (string) $row[ $column ] ) {
						$changes[ $column ] = $new;
					}
				}
				if ( $changes ) {
					$ident = array();
					foreach ( $key as $k ) {
						$ident[ $k ] = $row[ $k ];
					}
					if ( false === $wpdb->update( $table, $changes, $ident ) ) {
						return sprintf( __( 'The table %1$s could not be changed: %2$s', 'lighthouse-connector' ), $table, $wpdb->last_error );
					}
					++$state['rewritten'];
				}
				$state['cursor'] = array();
				foreach ( $key as $k ) {
					$state['cursor'][] = $row[ $k ];
				}
			}
			if ( count( $rows ) < $limit ) {
				++$state['rewrite_i'];
				$state['cursor'] = null;
				$state['offset'] = 0;
				return true;
			}
		}
		return true;
	}

	/**
	 * The columns of a table that hold text.
	 *
	 * @param string $table Table.
	 * @return string[]
	 */
	private static function text_columns( $table ) {
		global $wpdb;
		$out = array();
		foreach ( (array) $wpdb->get_results( 'SHOW COLUMNS FROM `' . esc_sql( $table ) . '`', ARRAY_A ) as $column ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			if ( isset( $column['Field'], $column['Type'] ) && preg_match( '/^(var)?char|text$|text\(|^enum|^set/i', (string) $column['Type'] ) && empty( $column['Extra'] ) ) {
				$out[] = (string) $column['Field'];
			}
		}
		return $out;
	}

	/* ------------------------------------------------------------------ exact */

	/**
	 * Removes the files of the site that the files archive does not hold. The list of files is taken
	 * once, then worked through with the time budget; folders that become empty go as well.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function prune_files( array &$state ) {
		$root    = trailingslashit( $state['to']['root'] );
		$present = $state['dir'] . '/present.list';
		$folders = $state['dir'] . '/folders.list';
		$keep    = self::kept_paths( $state );
		$held    = self::archive_names( $state );
		if ( null === $held ) {
			return __( 'The files archive cannot be opened.', 'lighthouse-connector' );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- lists in the own folder, read line by line.
		if ( $state['prune_pos'] < 0 ) {
			$out = fopen( $present, 'wb' );
			if ( ! $out ) {
				return __( 'No temporary file could be created.', 'lighthouse-connector' );
			}
			$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $root, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::LEAVES_ONLY, RecursiveIteratorIterator::CATCH_GET_CHILD );
			foreach ( $items as $item ) {
				$rel = substr( wp_normalize_path( $item->getPathname() ), strlen( $root ) );
				if ( $item->isLink() || ! $item->isFile() || false !== strpos( $rel, "\n" ) || isset( $held[ $rel ] ) || self::is_kept( $rel, $keep, $root ) ) {
					continue;
				}
				fwrite( $out, $rel . "\n" );
			}
			fclose( $out );
			$state['prune_pos'] = 0;
			return true;
		}
		$in = fopen( $present, 'rb' );
		if ( ! $in ) {
			return __( 'No temporary file could be created.', 'lighthouse-connector' );
		}
		$dirs = fopen( $folders, 'ab' );
		fseek( $in, $state['prune_pos'] );
		while ( ! self::out_of_time() ) {
			$line = fgets( $in );
			if ( false === $line ) {
				break;
			}
			$rel  = rtrim( $line, "\n" );
			$full = $root . $rel;
			if ( '' !== $rel && is_file( $full ) && ! is_link( $full ) && @unlink( $full ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- a file that cannot go stays.
				++$state['removed'];
				if ( $dirs ) {
					fwrite( $dirs, dirname( $rel ) . "\n" );
				}
			}
			$state['prune_pos'] = (int) ftell( $in );
		}
		$done = false === fgets( $in );
		fclose( $in );
		if ( $dirs ) {
			fclose( $dirs );
		}
		if ( ! $done ) {
			return true;
		}
		// Folders that the removed files leave empty go too, from the deepest up.
		$list = is_file( $folders ) ? array_unique( array_filter( array_map( 'trim', (array) file( $folders ) ), 'strlen' ) ) : array();
		usort(
			$list,
			function ( $a, $b ) {
				return substr_count( $b, '/' ) - substr_count( $a, '/' );
			}
		);
		foreach ( $list as $folder ) {
			while ( '' !== $folder && '.' !== $folder && ! self::is_kept( $folder, $keep, $root ) ) {
				$full = $root . $folder;
				if ( ! is_dir( $full ) || is_link( $full ) || count( (array) scandir( $full ) ) > 2 || ! @rmdir( $full ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
					break;
				}
				$folder = dirname( $folder );
			}
		}
		// phpcs:enable
		$state['phase'] = isset( $state['archives']['database'] ) ? 'unpack' : 'finish';
		return true;
	}

	/**
	 * Whether a path is one the restore leaves as it is, or lies in such a folder.
	 *
	 * A temporary file or working folder of the connector stays while a request may still use it;
	 * with the WordPress folder given, one that is older than that does not count as kept.
	 *
	 * @param string   $rel  Path inside the WordPress folder.
	 * @param string[] $keep Kept paths.
	 * @param string   $root WordPress folder with a trailing slash, or empty.
	 * @return bool
	 */
	private static function is_kept( $rel, array $keep, $root = '' ) {
		foreach ( $keep as $path ) {
			if ( $rel === $path || 0 === strpos( $rel . '/', $path . '/' ) ) {
				return true;
			}
		}
		if ( ! LHC_Temp::is_path( $rel ) && ! LHC_Temp::is_dir( basename( $rel ) ) ) {
			return false;
		}
		return '' === $root || ! LHC_Temp::is_stale( $root . $rel );
	}

	/**
	 * The names of the files the files archive holds, as keys.
	 *
	 * @param array $state State.
	 * @return array<string,bool>|null
	 */
	private static function archive_names( array $state ) {
		static $names = null;
		if ( null !== $names ) {
			return $names;
		}
		$zip = new ZipArchive();
		if ( true !== $zip->open( $state['dir'] . '/files.zip' ) ) {
			return null;
		}
		$names = array();
		for ( $i = 0; $i < $zip->numFiles; $i++ ) {
			$rel = self::safe_name( (string) $zip->getNameIndex( $i ) );
			if ( null !== $rel ) {
				$names[ $rel ] = true;
			}
		}
		$zip->close();
		return $names;
	}

	/**
	 * The tables and views of this site: those with its prefix, without those of another
	 * installation whose prefix begins with the same letters.
	 *
	 * @param string $prefix Table prefix.
	 * @return string[]
	 */
	private static function own_tables( $prefix ) {
		global $wpdb;
		$all    = (array) $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $prefix ) . '%' ) );
		$others = array();
		foreach ( $all as $table ) {
			// A table named <x>options with a longer prefix <x> marks another installation.
			if ( preg_match( '/^(.+)options$/', $table, $m ) && $m[1] !== $prefix && 0 === strpos( $m[1], $prefix ) ) {
				$others[] = $m[1];
			}
		}
		$own = array();
		foreach ( $all as $table ) {
			$foreign = false;
			foreach ( $others as $other ) {
				$foreign = $foreign || 0 === strpos( $table, $other );
			}
			if ( ! $foreign ) {
				$own[] = (string) $table;
			}
		}
		return $own;
	}

	/**
	 * Drops the tables and views the site had before and the dump did not bring.
	 *
	 * @param array $state State.
	 * @return true|string
	 */
	private static function drop_extra_tables( array &$state ) {
		global $wpdb;
		$views = array();
		foreach ( (array) $wpdb->get_results( 'SHOW FULL TABLES', ARRAY_N ) as $row ) {
			if ( isset( $row[1] ) && 'VIEW' === strtoupper( (string) $row[1] ) ) {
				$views[ (string) $row[0] ] = true;
			}
		}
		$wpdb->query( 'SET FOREIGN_KEY_CHECKS=0' );
		foreach ( array_diff( (array) $state['tables_had'], (array) $state['created'] ) as $table ) {
			if ( 0 !== strpos( $table, $state['to']['prefix'] ) || in_array( $table, array( $wpdb->options, $wpdb->users, $wpdb->usermeta ), true ) ) {
				continue;
			}
			$kind = isset( $views[ $table ] ) ? 'VIEW' : 'TABLE';
			if ( false === $wpdb->query( 'DROP ' . $kind . ' IF EXISTS `' . esc_sql( $table ) . '`' ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- name of an own table.
				return sprintf( __( 'The table %1$s could not be changed: %2$s', 'lighthouse-connector' ), $table, $wpdb->last_error );
			}
			++$state['dropped'];
		}
		return true;
	}

	/* ------------------------------------------------------------------ finish */

	/**
	 * Opens the site again and removes the folder of the restore.
	 *
	 * @param array $state State.
	 * @return true
	 */
	private static function finish( array &$state ) {
		wp_cache_flush();
		self::maintenance( false );
		self::drop_archives( $state );
		$state['status'] = 'done';
		$state['phase']  = 'done';
		$state['log'][]  = sprintf( __( '%1$d files written, %2$d left as they were, %3$d tables, %4$d rows with addresses changed', 'lighthouse-connector' ), $state['files'], $state['skipped'], $state['tables'], $state['rewritten'] );
		if ( $state['exact'] ) {
			/* translators: 1: number of files, 2: number of tables */
			$state['log'][] = sprintf( __( 'Exact: %1$d files and %2$d tables that the backup does not hold were removed', 'lighthouse-connector' ), $state['removed'], $state['dropped'] );
		}
		if ( ! $state['exact'] && $state['extra'] > 0 ) {
			/* translators: %d: number of files */
			$state['log'][] = sprintf( __( '%d files of the site are not in the backup and stayed as they were', 'lighthouse-connector' ), $state['extra'] );
		}
		LHC_State::log( 'restore', '', true, __( 'Restore complete; the site is open again', 'lighthouse-connector' ) );
		return true;
	}

	/**
	 * Removes the archives of a restore; its state stays for an hour, for the answer to the last
	 * question.
	 *
	 * @param array $state State.
	 */
	private static function drop_archives( array &$state ) {
		foreach ( array( 'database.zip', 'files.zip', 'database.sql', 'datenbank.sql', 'connection.json' ) as $name ) {
			if ( is_file( $state['dir'] . '/' . $name ) ) {
				wp_delete_file( $state['dir'] . '/' . $name );
			}
		}
		$state['expires'] = time() + 3600;
	}

	/**
	 * Removes the folder of a restore.
	 *
	 * @param string $dir Folder.
	 */
	private static function remove_dir( $dir ) {
		if ( '' === $dir || ! is_dir( $dir ) || false === strpos( basename( $dir ), 'lhc-restore-' ) ) {
			return;
		}
		$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $dir, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::CHILD_FIRST );
		foreach ( $items as $item ) {
			if ( $item->isDir() ) {
				rmdir( $item->getPathname() ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_rmdir
			} else {
				wp_delete_file( $item->getPathname() );
			}
		}
		rmdir( $dir ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_rmdir
	}
}
