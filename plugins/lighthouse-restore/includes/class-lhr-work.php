<?php
/**
 * The working folder of a restore and its state. Used by the backend and by the step endpoint,
 * which runs with a minimal WordPress (SHORTINIT): only functions of the base files are used here.
 *
 * @package LighthouseRestore
 */

defined( 'ABSPATH' ) || exit;

/**
 * One restore at a time; its folder lies in wp-content under a name nobody can guess, closed
 * for the web server where it reads .htaccess or web.config.
 */
class LHR_Work {

	const STATE  = 'state.json';
	const PREFIX = 'lighthouse-restore-';
	const TTL    = 86400;

	/**
	 * Names of the parts of a backup: the present one first, then the one of earlier backups.
	 */
	const ENTRIES = array(
		'database' => array( 'database.zip', 'datenbank.zip' ),
		'files'    => array( 'files.zip', 'dateien.zip' ),
		'dump'     => array( 'database.sql', 'datenbank.sql' ),
	);

	/**
	 * The name a part of a backup has in an archive: the first known one that is there, else the
	 * present one.
	 *
	 * @param ZipArchive $zip  Open archive.
	 * @param string     $part database, files or dump.
	 * @return string
	 */
	public static function entry_of( ZipArchive $zip, $part ) {
		foreach ( self::ENTRIES[ $part ] as $name ) {
			if ( false !== $zip->statName( $name ) ) {
				return $name;
			}
		}
		return self::ENTRIES[ $part ][0];
	}

	/**
	 * The folder of the restore in progress, or ''.
	 *
	 * @return string
	 */
	public static function dir() {
		foreach ( (array) glob( self::base() . self::PREFIX . '*', GLOB_ONLYDIR ) as $dir ) {
			if ( is_file( $dir . '/' . self::STATE ) ) {
				return (string) $dir;
			}
		}
		return '';
	}

	/**
	 * The folder the working folder lies in.
	 *
	 * @return string
	 */
	public static function base() {
		return rtrim( wp_normalize_path( WP_CONTENT_DIR ), '/' ) . '/';
	}

	/**
	 * Opens a new restore; one that was there goes.
	 *
	 * @return array|false State.
	 */
	public static function create() {
		self::clear();
		$dir = self::base() . self::PREFIX . bin2hex( random_bytes( 16 ) );
		// phpcs:disable WordPress.WP.AlternativeFunctions -- the own working folder.
		if ( ! mkdir( $dir, 0700 ) || ! mkdir( $dir . '/in', 0700 ) ) {
			return false;
		}
		file_put_contents( $dir . '/index.php', "<?php\n// Silence is golden.\n" );
		file_put_contents( $dir . '/.htaccess', "Require all denied\n" );
		file_put_contents( $dir . '/web.config', "<?xml version=\"1.0\"?>\n<configuration><system.webServer><authorization><deny users=\"*\" /></authorization></system.webServer></configuration>\n" );
		// phpcs:enable
		$state = array(
			'id'      => bin2hex( random_bytes( 8 ) ),
			'dir'     => $dir,
			'status'  => 'source',
			'phase'   => 'source',
			'expires' => time() + self::TTL,
			'source'  => array(),
			'facts'   => array(),
			'token'   => '',
			'log'     => array(),
			'error'   => null,
		);
		self::save( $state );
		return $state;
	}

	/**
	 * The state of the restore in progress, or null.
	 *
	 * @return array|null
	 */
	public static function state() {
		$dir = self::dir();
		if ( '' === $dir ) {
			return null;
		}
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_get_contents -- own folder.
		$state = json_decode( (string) file_get_contents( $dir . '/' . self::STATE ), true );
		if ( ! is_array( $state ) || empty( $state['id'] ) ) {
			return null;
		}
		$state['dir'] = $dir;
		if ( $state['expires'] < time() && ! in_array( $state['status'], array( 'running' ), true ) ) {
			self::clear();
			return null;
		}
		return $state;
	}

	/**
	 * Stores the state.
	 *
	 * @param array $state State.
	 */
	public static function save( array $state ) {
		if ( is_dir( $state['dir'] ) ) {
			// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- own folder.
			file_put_contents( $state['dir'] . '/' . self::STATE, wp_json_encode( $state ), LOCK_EX );
		}
	}

	/**
	 * Removes every working folder of a restore.
	 */
	public static function clear() {
		foreach ( (array) glob( self::base() . self::PREFIX . '*', GLOB_ONLYDIR ) as $dir ) {
			self::remove_dir( (string) $dir );
		}
	}

	/**
	 * Removes a folder with its content.
	 *
	 * @param string $dir Folder.
	 */
	public static function remove_dir( $dir ) {
		if ( '' === $dir || ! is_dir( $dir ) || is_link( $dir ) ) {
			return;
		}
		$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $dir, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::CHILD_FIRST );
		foreach ( $items as $item ) {
			if ( $item->isDir() && ! $item->isLink() ) {
				rmdir( $item->getPathname() ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_rmdir
			} else {
				unlink( $item->getPathname() ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
			}
		}
		rmdir( $dir ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_rmdir
	}

	/**
	 * A safe file name for an uploaded part: letters, digits, dot, dash and underscore.
	 *
	 * @param string $name Name.
	 * @return string
	 */
	public static function safe_file( $name ) {
		$name = (string) preg_replace( '/[^A-Za-z0-9._-]+/', '-', basename( str_replace( '\\', '/', (string) $name ) ) );
		$name = ltrim( $name, '.' );
		return '' === $name ? 'upload.zip' : substr( $name, -120 );
	}

	/**
	 * The parts of a split archive in order (name.zip.001, .002, …), or the one file.
	 *
	 * @param string[] $paths Files.
	 * @return string[]|null Null when the parts do not form one archive.
	 */
	public static function ordered_parts( array $paths ) {
		if ( 1 === count( $paths ) && ! preg_match( '/\.\d{3}$/', $paths[0] ) ) {
			return $paths;
		}
		$parts = array();
		$stem  = null;
		foreach ( $paths as $path ) {
			if ( ! preg_match( '/^(.*)\.(\d{3})$/', basename( $path ), $m ) ) {
				return null;
			}
			if ( null !== $stem && $stem !== $m[1] ) {
				return null;
			}
			$stem                 = $m[1];
			$parts[ (int) $m[2] ] = $path;
		}
		ksort( $parts );
		$expect = 1;
		foreach ( array_keys( $parts ) as $number ) {
			if ( $number !== $expect++ ) {
				return null;
			}
		}
		return array_values( $parts );
	}
}
