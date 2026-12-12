<?php
/**
 * Playing a backup onto this site in steps with a time budget. Runs in the step endpoint with a
 * minimal WordPress (SHORTINIT): the database, the base functions and nothing of the plugins,
 * the theme or the logged-in user, because the dump replaces all of them on the way.
 *
 * Errors and progress are reported as codes with values; the backend page turns them into text.
 *
 * @package LighthouseRestore
 */

defined( 'ABSPATH' ) || exit;

/**
 * Phases: extract (the two archives out of the backup file), prepare, files, prune (only exact),
 * unpack (the dump out of its archive), db, rewrite (addresses and paths), finish.
 */
class LHR_Engine {

	const BUDGET  = 8;
	const MAX_SQL = 67108864; // longest statement taken from a dump
	const ROWS    = 400;      // rows per read at most
	const READ    = 4194304;  // bytes per read aimed at

	/**
	 * Start of the current step.
	 *
	 * @var float
	 */
	private static $started = 0.0;

	/**
	 * Replacements of addresses and paths.
	 *
	 * @var array
	 */
	private static $pairs = array();

	/**
	 * Does work until the time is up and reports where the restore stands. Only one request works
	 * at a time; another one gets the progress.
	 *
	 * @param array $state State.
	 * @return array
	 */
	public static function step( array $state ) {
		self::$started = microtime( true );
		if ( 'running' !== $state['status'] ) {
			return self::progress( $state );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- lock file of the own folder.
		$lock = fopen( $state['dir'] . '/lock', 'c' );
		if ( ! $lock || ! flock( $lock, LOCK_EX | LOCK_NB ) ) {
			if ( $lock ) {
				fclose( $lock );
			}
			$out         = self::progress( $state );
			$out['busy'] = true;
			return $out;
		}
		// phpcs:enable
		ignore_user_abort( true );
		if ( function_exists( 'set_time_limit' ) ) {
			@set_time_limit( 'extract' === $state['phase'] || 'unpack' === $state['phase'] ? 0 : 180 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
		}
		try {
			while ( 'running' === $state['status'] && ! self::out_of_time() ) {
				$result = self::work( $state );
				if ( true !== $result ) {
					$state = self::fail( $state, $result );
					break;
				}
				LHR_Work::save( $state );
			}
		} catch ( Throwable $e ) {
			$state = self::fail( $state, array( 'exception', $e->getMessage() ) );
		}
		LHR_Work::save( $state );
		flock( $lock, LOCK_UN );
		fclose( $lock ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
		$out = self::progress( $state );
		if ( 'done' === $state['status'] ) {
			self::cleanup( $state );
		}
		return $out;
	}

	/**
	 * Whether the current step should end.
	 *
	 * @return bool
	 */
	private static function out_of_time() {
		return microtime( true ) - self::$started > self::BUDGET;
	}

	/**
	 * What the page shows of the restore.
	 *
	 * @param array $state State.
	 * @return array
	 */
	public static function progress( array $state ) {
		$values = array();
		switch ( $state['phase'] ) {
			case 'extract':
				$name   = empty( $state['extracted']['database'] ) ? 'database' : 'files';
				$path   = $state['dir'] . '/' . $name . '.zip';
				$values = array( $name, is_file( $path ) ? (int) filesize( $path ) : 0, (int) ( $state['sizes'][ $name ] ?? 0 ) );
				break;
			case 'files':
				$values = array( $state['entry'], $state['entries'] );
				break;
			case 'prune':
				$values = array( $state['removed'] );
				break;
			case 'db':
				$values = array( $state['sql_pos'], $state['sql_size'], $state['tables'] );
				break;
			case 'rewrite':
				$values = array( $state['rewrite_i'], count( $state['rewrite_t'] ) );
				break;
		}
		return array(
			'status' => $state['status'],
			'phase'  => $state['phase'],
			'values' => $values,
			'error'  => $state['error'],
			'result' => 'done' === $state['status'] ? array(
				'files'     => $state['files'],
				'skipped'   => $state['skipped'],
				'tables'    => $state['tables'],
				'rewritten' => $state['rewritten'],
				'removed'   => $state['removed'],
				'dropped'   => $state['dropped'],
				'login'     => $state['to']['siteurl'] . '/wp-login.php',
				'home'      => $state['to']['home'],
			) : null,
		);
	}

	/**
	 * Ends the restore with an error.
	 *
	 * @param array $state State.
	 * @param array $error Code and values.
	 * @return array
	 */
	private static function fail( array $state, array $error ) {
		$state['status'] = 'failed';
		$state['error']  = $error;
		unset( $state['password'] );
		if ( in_array( $state['phase'], array( 'extract', 'prepare' ), true ) ) {
			// Nothing of the site was touched yet.
			self::maintenance( false );
		}
		foreach ( array( 'database.zip', 'files.zip', 'database.sql', 'datenbank.sql' ) as $name ) {
			if ( is_file( $state['dir'] . '/' . $name ) ) {
				unlink( $state['dir'] . '/' . $name ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
			}
		}
		return $state;
	}

	/**
	 * Does work in the current phase.
	 *
	 * @param array $state State.
	 * @return true|array Error.
	 */
	private static function work( array &$state ) {
		switch ( $state['phase'] ) {
			case 'extract':
				return self::extract( $state );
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
		return array( 'state' );
	}

	/* ------------------------------------------------------------------ extract */

	/**
	 * Takes one of the two archives out of the backup file, decrypted with its password. An
	 * archive is taken in one go; the request goes on when the browser stops waiting.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function extract( array &$state ) {
		foreach ( array( 'database', 'files' ) as $name ) {
			if ( ! empty( $state['extracted'][ $name ] ) ) {
				continue;
			}
			$zip = new ZipArchive();
			if ( true !== $zip->open( $state['bundle'] ) ) {
				return array( 'bundle_open' );
			}
			$entry = LHR_Work::entry_of( $zip, $name );
			$stat  = $zip->statName( $entry );
			if ( ! $stat ) {
				$zip->close();
				return array( 'bundle_missing', $entry );
			}
			if ( ! empty( $state['password'] ) ) {
				$zip->setPassword( (string) $state['password'] );
			}
			$in     = $zip->getStream( $entry );
			$target = $state['dir'] . '/' . $name . '.zip';
			// phpcs:disable WordPress.WP.AlternativeFunctions -- streamed into the own folder.
			$out  = $in ? fopen( $target, 'wb' ) : false;
			$hash = hash_init( 'sha256' );
			$ok   = (bool) $out;
			while ( $ok && ! feof( $in ) ) {
				$data = fread( $in, 1048576 );
				if ( false === $data ) {
					$ok = false;
					break;
				}
				hash_update( $hash, $data );
				$ok = strlen( $data ) === (int) fwrite( $out, $data );
			}
			if ( $in ) {
				fclose( $in );
			}
			if ( $out ) {
				fclose( $out );
			}
			// phpcs:enable
			$zip->close();
			clearstatcache( true, $target );
			$want = (string) ( $state['facts'][ 'database' === $name ? 'db_sha256' : 'files_sha256' ] ?? '' );
			if ( ! $ok || (int) filesize( $target ) !== (int) $stat['size'] || ( '' !== $want && ! hash_equals( $want, hash_final( $hash ) ) ) ) {
				return array( 'extract_failed', $entry );
			}
			$state['extracted'][ $name ] = true;
			return true;
		}
		unset( $state['password'] );
		if ( 'facts' !== self::read_facts( $state ) ) {
			return array( 'facts_missing' );
		}
		$state['phase'] = 'prepare';
		return true;
	}

	/**
	 * Reads what the backup is of from the manifest inside its archives, or from the head and the
	 * options of the dump.
	 *
	 * @param array $state State.
	 * @return string 'facts' when known.
	 */
	private static function read_facts( array &$state ) {
		foreach ( array( 'database', 'files' ) as $name ) {
			$zip = new ZipArchive();
			if ( true !== $zip->open( $state['dir'] . '/' . $name . '.zip' ) ) {
				continue;
			}
			$raw = $zip->getFromName( 'lighthouse-backup.json' );
			$zip->close();
			$m = is_string( $raw ) ? json_decode( $raw, true ) : null;
			if ( is_array( $m ) && ! empty( $m['site']['prefix'] ) && ! empty( $m['site']['home'] ) ) {
				$state['from'] = array(
					'prefix' => (string) $m['site']['prefix'],
					'home'   => (string) $m['site']['home'],
					'root'   => isset( $m['site']['root'] ) ? rtrim( wp_normalize_path( (string) $m['site']['root'] ), '/' ) : '',
				);
				break;
			}
		}
		if ( empty( $state['from']['prefix'] ) ) {
			$found = self::facts_from_dump( $state );
			if ( $found ) {
				$state['from'] = $found;
			}
		}
		return ! empty( $state['from']['prefix'] ) && preg_match( '/^[A-Za-z0-9_]{1,64}$/', $state['from']['prefix'] ) ? 'facts' : '';
	}

	/**
	 * The table prefix from the head of the dump and the address from its options.
	 *
	 * @param array $state State.
	 * @return array|null
	 */
	private static function facts_from_dump( array $state ) {
		$zip = new ZipArchive();
		if ( true !== $zip->open( $state['dir'] . '/database.zip' ) ) {
			return null;
		}
		$in = $zip->getStream( LHR_Work::entry_of( $zip, 'dump' ) );
		if ( ! $in ) {
			$zip->close();
			return null;
		}
		$prefix = '';
		$home   = '';
		$table  = '';
		$lines  = 0;
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fgets
		while ( ( '' === $prefix || '' === $home ) && false !== ( $line = fgets( $in ) ) ) {
			++$lines;
			if ( '' === $prefix && $lines < 50 && preg_match( '/^-- WordPress \S+, table prefix ([A-Za-z0-9_]+)/', $line, $m ) ) {
				$prefix = $m[1];
			}
			if ( preg_match( '/^INSERT INTO `([^`]+)`/', $line, $m ) ) {
				$table = $m[1];
			}
			if ( '' !== $prefix && $table === $prefix . 'options' && preg_match( "/\(\d+,\s*'home',\s*'([^']*)'/", $line, $m ) ) {
				$home = str_replace( '\/', '/', $m[1] );
			}
		}
		fclose( $in ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
		$zip->close();
		return '' !== $prefix && '' !== $home ? array(
			'prefix' => $prefix,
			'home'   => $home,
			'root'   => '',
		) : null;
	}

	/* ------------------------------------------------------------------ prepare */

	/**
	 * Closes the site for visitors.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function prepare( array &$state ) {
		if ( ! self::maintenance( true ) ) {
			return array( 'maintenance' );
		}
		if ( $state['exact'] ) {
			$state['tables_had'] = self::own_tables( $state['to']['prefix'] );
		}
		$state['phase'] = 'files';
		return true;
	}

	/**
	 * Writes or removes the maintenance file; the step endpoint passes it.
	 *
	 * @param bool $on Whether the site is closed.
	 * @return bool
	 */
	private static function maintenance( $on ) {
		$path = ABSPATH . '.maintenance';
		if ( ! $on ) {
			// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_get_contents -- small file.
			if ( is_file( $path ) && false !== strpos( (string) file_get_contents( $path ), 'Lighthouse Restore' ) ) {
				unlink( $path ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
			}
			return true;
		}
		$code = "<?php\n// WP Lighthouse Restore: a restore is in progress.\n"
			. "\$lhr_uri = isset( \$_SERVER['REQUEST_URI'] ) ? (string) \$_SERVER['REQUEST_URI'] : '';\n"
			. "\$upgrading = false !== strpos( \$lhr_uri, 'lighthouse-restore/step.php' ) ? 0 : time();\n";
		return false !== file_put_contents( $path, $code ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
	}

	/* ------------------------------------------------------------------ files */

	/**
	 * Unpacks the files archive over the WordPress folder.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function unpack_files( array &$state ) {
		$zip = new ZipArchive();
		if ( true !== $zip->open( $state['dir'] . '/files.zip' ) ) {
			return array( 'files_open' );
		}
		$root = $state['to']['root'] . '/';
		if ( ! $state['entries'] ) {
			$state['entries'] = $zip->numFiles;
		}
		$keep = self::kept_paths( $state );
		while ( $state['entry'] < $zip->numFiles && ! self::out_of_time() ) {
			$i    = $state['entry'];
			$name = (string) $zip->getNameIndex( $i );
			++$state['entry'];
			$rel = self::safe_name( $name );
			if ( null === $rel || self::is_kept( $rel, $keep ) ) {
				if ( null !== $rel && '.htaccess' === $rel ) {
					$state['htaccess'] = self::wordpress_block( (string) $zip->getFromIndex( $i ) );
				}
				++$state['skipped'];
				continue;
			}
			$full = $root . $rel;
			if ( '/' === substr( $name, -1 ) ) {
				if ( ! is_dir( $full ) && ! wp_mkdir_p( $full ) ) {
					$zip->close();
					return array( 'folder', $rel );
				}
				continue;
			}
			$parent = dirname( $full );
			if ( ! is_dir( $parent ) && ! wp_mkdir_p( $parent ) ) {
				$zip->close();
				return array( 'folder', dirname( $rel ) );
			}
			$in = $zip->getStream( $name );
			if ( ! $in ) {
				$zip->close();
				return array( 'file_read', $rel );
			}
			$part = $parent . '/.lhr-part-' . substr( md5( $rel ), 0, 16 );
			// phpcs:disable WordPress.WP.AlternativeFunctions -- streamed into a local file.
			$out = fopen( $part, 'wb' );
			if ( ! $out ) {
				fclose( $in );
				$zip->close();
				return array( 'file_write', $rel );
			}
			$ok = false !== stream_copy_to_stream( $in, $out );
			fclose( $in );
			fclose( $out );
			$existed = is_file( $full );
			$attr    = 0;
			$opsys   = 0;
			$zip->getExternalAttributesIndex( $i, $opsys, $attr );
			$mode = $existed ? ( fileperms( $full ) & 0777 ) : ( ( $attr >> 16 ) & 0777 );
			chmod( $part, $mode ? $mode : ( defined( 'FS_CHMOD_FILE' ) ? FS_CHMOD_FILE : 0644 ) );
			if ( ! $ok || is_dir( $full ) || ! rename( $part, $full ) ) {
				@unlink( $part ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
				$zip->close();
				return array( 'file_write', $rel );
			}
			// phpcs:enable
			++$state['files'];
		}
		$zip->close();
		if ( $state['entry'] >= $state['entries'] ) {
			if ( function_exists( 'opcache_reset' ) ) {
				@opcache_reset(); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
			}
			$state['phase'] = $state['exact'] ? 'prune' : 'unpack';
		}
		return true;
	}

	/**
	 * The part of a .htaccess that WordPress writes itself.
	 *
	 * @param string $text Content.
	 * @return string
	 */
	private static function wordpress_block( $text ) {
		if ( preg_match( '/# BEGIN WordPress.*?# END WordPress/s', $text, $m ) ) {
			return $m[0] . "\n";
		}
		return '';
	}

	/**
	 * Paths of the site that a restore leaves as they are: the configuration of this server, its
	 * drop-ins and caches, this plugin and the working folder.
	 *
	 * @param array $state State.
	 * @return string[]
	 */
	private static function kept_paths( array $state ) {
		$root    = $state['to']['root'] . '/';
		$keep    = array( 'wp-config.php', '.htaccess', '.user.ini', 'php.ini', 'web.config', 'RESTORE.txt', 'WIEDERHERSTELLEN.txt', 'lighthouse-backup.json', '.maintenance' );
		$content = rtrim( wp_normalize_path( WP_CONTENT_DIR ), '/' );
		$inside  = 0 === strpos( $content . '/', $root ) ? substr( $content, strlen( $root ) ) : '';
		if ( '' !== $inside ) {
			foreach ( array( 'cache', 'upgrade', 'upgrade-temp-backup', 'object-cache.php', 'advanced-cache.php', 'db.php', 'db-error.php', 'sunrise.php', 'fatal-error-handler.php', 'maintenance.php', 'php-error.php' ) as $item ) {
				$keep[] = $inside . '/' . $item;
			}
		}
		foreach ( array( dirname( __DIR__ ), $state['dir'], (string) ( $state['source']['path'] ?? '' ) ) as $path ) {
			$path = wp_normalize_path( $path );
			if ( '' !== $path && 0 === strpos( $path, $root ) ) {
				$keep[] = substr( $path, strlen( $root ) );
			}
		}
		return $keep;
	}

	/**
	 * Whether a path is one the restore leaves as it is, or lies in such a folder.
	 *
	 * @param string   $rel  Path inside the WordPress folder.
	 * @param string[] $keep Kept paths.
	 * @return bool
	 */
	private static function is_kept( $rel, array $keep ) {
		foreach ( $keep as $path ) {
			if ( $rel === $path || 0 === strpos( $rel . '/', $path . '/' ) ) {
				return true;
			}
		}
		$base = basename( $rel );
		return 0 === strpos( $base, LHR_Work::PREFIX ) || 0 === strpos( $base, '.lhr-part-' ) || 0 === strpos( $base, 'lhc-restore-' ) || 0 === strpos( $base, 'lhc-backup-' );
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
			if ( '' === $part || '.' === $part || '..' === $part || 0 === strpos( $part, '.lhr-part-' ) ) {
				return null;
			}
		}
		return $rel;
	}

	/**
	 * Removes the files of the site that the files archive does not hold.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function prune_files( array &$state ) {
		$root    = $state['to']['root'] . '/';
		$present = $state['dir'] . '/present.list';
		$keep    = self::kept_paths( $state );
		// phpcs:disable WordPress.WP.AlternativeFunctions -- lists in the own folder, read line by line.
		if ( $state['prune_pos'] < 0 ) {
			$held = array();
			$zip  = new ZipArchive();
			if ( true !== $zip->open( $state['dir'] . '/files.zip' ) ) {
				return array( 'files_open' );
			}
			for ( $i = 0; $i < $zip->numFiles; $i++ ) {
				$rel = self::safe_name( (string) $zip->getNameIndex( $i ) );
				if ( null !== $rel ) {
					$held[ $rel ] = true;
				}
			}
			$zip->close();
			$out = fopen( $present, 'wb' );
			if ( ! $out ) {
				return array( 'tmp' );
			}
			$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $root, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::LEAVES_ONLY, RecursiveIteratorIterator::CATCH_GET_CHILD );
			foreach ( $items as $item ) {
				$rel = substr( wp_normalize_path( $item->getPathname() ), strlen( $root ) );
				if ( $item->isLink() || ! $item->isFile() || false !== strpos( $rel, "\n" ) || isset( $held[ $rel ] ) || self::is_kept( $rel, $keep ) ) {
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
			return array( 'tmp' );
		}
		fseek( $in, $state['prune_pos'] );
		while ( ! self::out_of_time() ) {
			$line = fgets( $in );
			if ( false === $line ) {
				break;
			}
			$full = $root . rtrim( $line, "\n" );
			if ( is_file( $full ) && ! is_link( $full ) && @unlink( $full ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- a file that cannot go stays.
				++$state['removed'];
			}
			$state['prune_pos'] = (int) ftell( $in );
		}
		$done = false === fgets( $in );
		fclose( $in );
		// phpcs:enable
		if ( $done ) {
			$state['phase'] = 'unpack';
		}
		return true;
	}

	/* ------------------------------------------------------------------ database */

	/**
	 * Takes the dump out of its archive.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function unpack_sql( array &$state ) {
		$target = $state['dir'] . '/database.sql';
		$zip    = new ZipArchive();
		if ( true !== $zip->open( $state['dir'] . '/database.zip' ) ) {
			return array( 'database_open' );
		}
		$entry = LHR_Work::entry_of( $zip, 'dump' );
		$stat  = $zip->statName( $entry );
		$in    = $stat ? $zip->getStream( $entry ) : false;
		if ( ! $in ) {
			$zip->close();
			return array( 'no_dump' );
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
			return array( 'dump_unpack' );
		}
		unlink( $state['dir'] . '/database.zip' ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
		$state['sql_size'] = (int) $stat['size'];
		$state['sql_pos']  = 0;
		$state['phase']    = 'db';
		return true;
	}

	/**
	 * Runs the statements of the dump, from where the last step stopped.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function import( array &$state ) {
		global $wpdb;
		// phpcs:disable WordPress.WP.AlternativeFunctions -- the dump is read from a local file.
		$handle = fopen( $state['dir'] . '/database.sql', 'rb' );
		if ( ! $handle ) {
			return array( 'dump_read' );
		}
		fseek( $handle, $state['sql_pos'] );
		$wpdb->query( 'SET FOREIGN_KEY_CHECKS=0' );
		$wpdb->query( "SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'" );
		$wpdb->query( "SET time_zone='+00:00'" );
		$suppress  = $wpdb->suppress_errors( true );
		$statement = '';
		$from      = $state['from']['prefix'];
		$to        = $state['to']['prefix'];
		$hold      = false; // between a DROP TABLE and the CREATE TABLE that follows, the step does not end
		while ( $hold || ! self::out_of_time() ) {
			$line = fgets( $handle );
			if ( false === $line ) {
				$rest = rtrim( $statement );
				if ( '' !== $rest && substr( $rest, -strlen( $state['terminator'] ) ) === $state['terminator'] ) {
					$line      = "\n";
					$statement = $rest;
				} else {
					fclose( $handle );
					$wpdb->suppress_errors( $suppress );
					if ( '' !== $rest ) {
						return array( 'dump_cut' );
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
				return array( 'sql_long' );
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
				return array( 'sql_refused', substr( (string) preg_replace( '/\s+/', ' ', $sql ), 0, 60 ), $error );
			}
			++$state['statements'];
			$hold = 0 === stripos( $sql, 'DROP TABLE' );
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
			$break = strpos( $sql, "\n" );
			$head  = false === $break ? $sql : substr( $sql, 0, $break );
			$rest  = false === $break ? '' : substr( $sql, $break );
			return preg_replace( $pattern, '`' . $to, $head, 1 ) . $rest;
		}
		return (string) preg_replace( $pattern, '`' . $to, $sql );
	}

	/**
	 * After the last statement: the prefix of this site, its addresses, and nothing of the
	 * connection to Lighthouse the backed-up site had.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function after_import( array &$state ) {
		global $wpdb;
		wp_cache_flush();
		$from = $state['from']['prefix'];
		$to   = $state['to']['prefix'];
		$opt  = $to . 'options';
		$meta = $to . 'usermeta';
		$usr  = $to . 'users';
		// phpcs:disable WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- names of the own tables.
		if ( $from !== $to ) {
			$wpdb->query( $wpdb->prepare( "UPDATE `{$opt}` SET option_name = %s WHERE option_name = %s", $to . 'user_roles', $from . 'user_roles' ) );
			$wpdb->query( $wpdb->prepare( "UPDATE `{$meta}` SET meta_key = CONCAT(%s, SUBSTRING(meta_key, %d)) WHERE meta_key LIKE %s", $to, strlen( $from ) + 1, $wpdb->esc_like( $from ) . '%' ) );
		}
		// The connection of the backed-up site to Lighthouse goes: its keys and its technical users.
		$wpdb->query( "DELETE FROM `{$opt}` WHERE option_name LIKE 'lhc\\_%' OR option_name LIKE '\\_transient\\_lhc\\_%' OR option_name LIKE '\\_transient\\_timeout\\_lhc\\_%' OR option_name LIKE '\\_site\\_transient\\_lhc\\_%' OR option_name LIKE '\\_site\\_transient\\_timeout\\_lhc\\_%'" );
		$wpdb->query( "DELETE FROM `{$usr}` WHERE ID IN (SELECT user_id FROM `{$meta}` WHERE meta_key = 'lhc_tech_user')" );
		$wpdb->query( "DELETE FROM `{$meta}` WHERE meta_key = 'lhc_tech_user' OR user_id NOT IN (SELECT ID FROM `{$usr}`)" );
		// The site keeps the address it has here.
		$wpdb->query( $wpdb->prepare( "UPDATE `{$opt}` SET option_value = %s WHERE option_name = 'home'", $state['to']['home'] ) );
		$wpdb->query( $wpdb->prepare( "UPDATE `{$opt}` SET option_value = %s WHERE option_name = 'siteurl'", $state['to']['siteurl'] ) );
		$wpdb->query( "DELETE FROM `{$opt}` WHERE option_name = 'rewrite_rules'" );
		// phpcs:enable
		if ( '' !== $wpdb->last_error ) {
			return array( 'after', $wpdb->last_error );
		}
		wp_cache_flush();
		if ( $state['exact'] ) {
			$dropped = self::drop_extra_tables( $state );
			if ( true !== $dropped ) {
				return $dropped;
			}
		}
		unlink( $state['dir'] . '/database.sql' ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
		$state['phase']     = 'rewrite';
		$state['rewrite_t'] = self::needs_rewrite( $state ) ? self::tables( $to ) : array();
		return true;
	}

	/**
	 * Whether addresses or paths of the backed-up site differ from those here.
	 *
	 * @param array $state State.
	 * @return bool
	 */
	private static function needs_rewrite( array $state ) {
		$from_home = rtrim( (string) $state['from']['home'], '/' );
		$from_root = (string) $state['from']['root'];
		return ( '' !== $from_home && strtolower( $from_home ) !== strtolower( $state['to']['home'] ) ) || ( '' !== $from_root && $from_root !== $state['to']['root'] );
	}

	/**
	 * The tables of the site (no views).
	 *
	 * @param string $prefix Table prefix.
	 * @return string[]
	 */
	private static function tables( $prefix ) {
		global $wpdb;
		$out = array();
		foreach ( (array) $wpdb->get_results( $wpdb->prepare( 'SHOW FULL TABLES LIKE %s', $wpdb->esc_like( $prefix ) . '%' ), ARRAY_N ) as $row ) {
			if ( isset( $row[1] ) && 'BASE TABLE' === strtoupper( (string) $row[1] ) ) {
				$out[] = (string) $row[0];
			}
		}
		return $out;
	}

	/**
	 * The tables and views of this site, without those of another installation whose prefix
	 * begins with the same letters.
	 *
	 * @param string $prefix Table prefix.
	 * @return string[]
	 */
	private static function own_tables( $prefix ) {
		global $wpdb;
		$all    = (array) $wpdb->get_col( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $prefix ) . '%' ) );
		$others = array();
		foreach ( $all as $table ) {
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
	 * @return true|array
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
		$prefix = $state['to']['prefix'];
		foreach ( array_diff( (array) $state['tables_had'], (array) $state['created'] ) as $table ) {
			if ( 0 !== strpos( $table, $prefix ) || in_array( $table, array( $prefix . 'options', $prefix . 'users', $prefix . 'usermeta' ), true ) ) {
				continue;
			}
			$kind = isset( $views[ $table ] ) ? 'VIEW' : 'TABLE';
			if ( false === $wpdb->query( 'DROP ' . $kind . ' IF EXISTS `' . esc_sql( $table ) . '`' ) ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- name of an own table.
				return array( 'table_change', $table, $wpdb->last_error );
			}
			++$state['dropped'];
		}
		return true;
	}

	/* ------------------------------------------------------------------ rewrite */

	/**
	 * Replaces the addresses and paths of the backed-up site in the tables, row by row.
	 *
	 * @param array $state State.
	 * @return true|array
	 */
	private static function rewrite( array &$state ) {
		global $wpdb;
		$tables = $state['rewrite_t'];
		if ( $state['rewrite_i'] >= count( $tables ) ) {
			$state['phase'] = 'finish';
			return true;
		}
		self::$pairs = self::pairs_between( $state['from']['home'], $state['from']['root'], $state['to']['home'], $state['to']['root'] );
		$table       = $tables[ $state['rewrite_i'] ];
		if ( null === $state['cursor'] ) {
			$state['key']  = self::row_key( $table );
			$state['rows'] = self::rows_per_read( $table );
			$state['text'] = self::text_columns( $table );
			if ( ! $state['text'] || ! $state['key'] ) {
				++$state['rewrite_i'];
				return true;
			}
		}
		$key     = (array) $state['key'];
		$columns = '`' . implode( '`,`', array_map( 'esc_sql', $key ) ) . '`';
		$limit   = max( 1, (int) $state['rows'] );
		$posts   = $state['to']['prefix'] . 'posts';
		while ( ! self::out_of_time() ) {
			$where = '';
			if ( is_array( $state['cursor'] ) && $state['cursor'] ) {
				$marks = implode( ',', array_fill( 0, count( $key ), '%s' ) );
				$where = $wpdb->prepare( ' WHERE (' . $columns . ') > (' . $marks . ')', array_map( 'strval', $state['cursor'] ) ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			}
			$rows = $wpdb->get_results( 'SELECT * FROM `' . esc_sql( $table ) . '`' . $where . ' ORDER BY ' . $columns . ' LIMIT ' . $limit, ARRAY_A ); // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			if ( '' !== $wpdb->last_error ) {
				return array( 'table_read', $table, $wpdb->last_error );
			}
			foreach ( (array) $rows as $row ) {
				$changes = array();
				foreach ( (array) $state['text'] as $column ) {
					if ( ! isset( $row[ $column ] ) || ( $table === $posts && 'guid' === $column ) ) {
						continue;
					}
					$new = self::replace( (string) $row[ $column ] );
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
						return array( 'table_change', $table, $wpdb->last_error );
					}
					++$state['rewritten'];
				}
				$state['cursor'] = array();
				foreach ( $key as $k ) {
					$state['cursor'][] = $row[ $k ];
				}
			}
			if ( count( (array) $rows ) < $limit ) {
				++$state['rewrite_i'];
				$state['cursor'] = null;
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

	/**
	 * The columns that order the rows of a table without gaps: its primary key, otherwise a
	 * unique key without empty values.
	 *
	 * @param string $table Table.
	 * @return string[]
	 */
	private static function row_key( $table ) {
		global $wpdb;
		$sets = array();
		foreach ( (array) $wpdb->get_results( 'SHOW KEYS FROM `' . esc_sql( $table ) . '`', ARRAY_A ) as $key ) { // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared
			if ( ! isset( $key['Key_name'], $key['Column_name'], $key['Non_unique'] ) || 0 !== (int) $key['Non_unique'] ) {
				continue;
			}
			$name = (string) $key['Key_name'];
			if ( ! isset( $sets[ $name ] ) ) {
				$sets[ $name ] = array(
					'columns' => array(),
					'usable'  => true,
				);
			}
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
	 * How many rows of a table one read takes: fewer where the rows are large.
	 *
	 * @param string $table Table.
	 * @return int
	 */
	private static function rows_per_read( $table ) {
		global $wpdb;
		$status  = $wpdb->get_row( $wpdb->prepare( 'SHOW TABLE STATUS LIKE %s', $wpdb->esc_like( $table ) ), ARRAY_A );
		$average = is_array( $status ) && ! empty( $status['Avg_row_length'] ) ? (int) $status['Avg_row_length'] : 0;
		return $average > 0 ? max( 5, min( self::ROWS, (int) floor( self::READ / $average ) ) ) : self::ROWS;
	}

	/**
	 * The replacements that move addresses and paths from one place of a site to another.
	 *
	 * @param string $from_home Address of the backed-up site.
	 * @param string $from_root WordPress folder of the backed-up site.
	 * @param string $to        Address here, without trailing slash.
	 * @param string $to_dir    WordPress folder here, without trailing slash.
	 * @return array
	 */
	public static function pairs_between( $from_home, $from_root, $to, $to_dir ) {
		$home    = rtrim( (string) $from_home, '/' );
		$bare    = (string) preg_replace( '#^https?://#', '', $home );
		$to      = rtrim( (string) $to, '/' );
		$to_bare = (string) preg_replace( '#^https?://#', '', $to );
		$end     = '(?![A-Za-z0-9\-]|\.[A-Za-z0-9])';
		$json    = function ( $text ) {
			return str_replace( '/', '\/', $text );
		};
		$names   = array( $bare, 0 === stripos( $bare, 'www.' ) ? substr( $bare, 4 ) : 'www.' . $bare );
		$pairs   = array();
		if ( '' !== $bare ) {
			foreach ( $names as $name ) {
				foreach ( array( 'https://' . $name, 'http://' . $name ) as $from ) {
					$pairs[ '#' . preg_quote( $from, '#' ) . $end . '#' ]                             = $to;
					$pairs[ '#' . preg_quote( $json( $from ), '#' ) . $end . '#' ]                    = $json( $to );
					$pairs[ '#' . preg_quote( rawurlencode( $from ), '#' ) . '(?![A-Za-z0-9\-.])#i' ] = rawurlencode( $to );
				}
			}
			foreach ( $names as $name ) {
				$pairs[ '#(?<![:A-Za-z0-9])' . preg_quote( '//' . $name, '#' ) . $end . '#' ]              = '//' . $to_bare;
				$pairs[ '#(?<![:A-Za-z0-9\\\\])' . preg_quote( $json( '//' . $name ), '#' ) . $end . '#' ] = $json( '//' . $to_bare );
			}
		}
		$root = rtrim( (string) $from_root, '/' );
		if ( strlen( $root ) > 1 && $root !== rtrim( (string) $to_dir, '/' ) ) {
			$pairs[ '#' . preg_quote( $root, '#' ) . '(?![A-Za-z0-9_\-])#' ]          = $to_dir;
			$pairs[ '#' . preg_quote( $json( $root ), '#' ) . '(?![A-Za-z0-9_\-])#' ] = $json( $to_dir );
		}
		return $pairs;
	}

	/**
	 * Uses given replacements; for tests.
	 *
	 * @param array $pairs Pairs from pairs_between().
	 */
	public static function use_pairs( array $pairs ) {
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
			return $value;
		}
		$out = preg_replace( array_keys( self::$pairs ), array_values( self::$pairs ), $value );
		return null === $out ? $value : $out;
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
		switch ( $s[ $i ] ) {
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

	/* ------------------------------------------------------------------ finish */

	/**
	 * Opens the site again; a server that reads .htaccess gets the rules of WordPress when the site
	 * has none yet.
	 *
	 * @param array $state State.
	 * @return true
	 */
	private static function finish( array &$state ) {
		wp_cache_flush();
		$htaccess = $state['to']['root'] . '/.htaccess';
		$software = isset( $_SERVER['SERVER_SOFTWARE'] ) ? strtolower( (string) $_SERVER['SERVER_SOFTWARE'] ) : ''; // phpcs:ignore WordPress.Security.ValidatedSanitizedInput.InputNotSanitized
		if ( ! is_file( $htaccess ) && ( false !== strpos( $software, 'apache' ) || false !== strpos( $software, 'litespeed' ) ) ) {
			$block = '' !== (string) ( $state['htaccess'] ?? '' ) ? (string) $state['htaccess'] : "# BEGIN WordPress\n<IfModule mod_rewrite.c>\nRewriteEngine On\nRewriteBase /\nRewriteRule ^index\\.php$ - [L]\nRewriteCond %{REQUEST_FILENAME} !-f\nRewriteCond %{REQUEST_FILENAME} !-d\nRewriteRule . /index.php [L]\n</IfModule>\n# END WordPress\n";
			file_put_contents( $htaccess, $block ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents
		}
		self::maintenance( false );
		$state['status'] = 'done';
		$state['phase']  = 'done';
		return true;
	}

	/**
	 * After the restore: the working folder goes, and if chosen the backup file that was picked
	 * from the folder and this plugin itself.
	 *
	 * @param array $state State.
	 */
	private static function cleanup( array $state ) {
		if ( ! empty( $state['drop_source'] ) && ! empty( $state['source']['path'] ) ) {
			foreach ( (array) $state['source']['parts'] as $part ) {
				if ( is_file( $part ) ) {
					unlink( $part ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
				}
			}
		}
		LHR_Work::remove_dir( $state['dir'] );
		if ( ! empty( $state['drop_plugin'] ) ) {
			LHR_Work::remove_dir( dirname( __DIR__ ) );
		}
	}
}
