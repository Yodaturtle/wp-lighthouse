<?php
/**
 * The short-lived files and folders the connector writes into the WordPress folder: how they
 * are named, and the removal of those a broken-off request left behind.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Names and clean-up of the connector's temporary files.
 */
class LHC_Temp {

	/**
	 * From this age on a temporary file belongs to no request that still runs.
	 */
	const STALE = 21600;

	/**
	 * Whether a file name is one of the connector's temporary files: a file that is being
	 * written, the test file of the security check, the check file of a staging copy.
	 *
	 * @param string $base File name without folders.
	 * @return bool
	 */
	public static function is_file( $base ) {
		return 0 === strpos( $base, '.lhc-part-' )
			|| '.lhpart' === substr( $base, -7 )
			|| (bool) preg_match( '/^lhc-test-[a-z0-9]{12}\.php$/', $base )
			|| (bool) preg_match( '/^lighthouse-staging-check-[a-z0-9]{8}\.txt$/', $base );
	}

	/**
	 * Whether a folder name is one of the connector's working folders of a backup or a restore.
	 *
	 * @param string $base Folder name without parents.
	 * @return bool
	 */
	public static function is_dir( $base ) {
		return (bool) preg_match( '/^lhc-(backup|restore)-[a-z0-9-]{20,}$/', $base );
	}

	/**
	 * Whether a path inside the WordPress folder names a temporary file or lies in a working folder.
	 *
	 * @param string $rel Path with forward slashes.
	 * @return bool
	 */
	public static function is_path( $rel ) {
		$parts = explode( '/', $rel );
		$base  = (string) array_pop( $parts );
		if ( self::is_file( $base ) ) {
			return true;
		}
		foreach ( $parts as $part ) {
			if ( self::is_dir( $part ) ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Whether a temporary file is old enough to belong to no running request.
	 *
	 * @param string $path Full path.
	 * @return bool
	 */
	public static function is_stale( $path ) {
		$time = @filemtime( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- a file may vanish meanwhile.
		return false !== $time && $time < time() - self::STALE;
	}

	/**
	 * Removes the test files in a folder that an earlier, broken-off check left behind.
	 *
	 * @param string $dir     Folder.
	 * @param string $pattern Pattern of the names, as for glob.
	 * @param int    $age     Seconds a file must be old.
	 */
	public static function drop_old( $dir, $pattern, $age = 600 ) {
		foreach ( (array) glob( trailingslashit( $dir ) . $pattern ) as $file ) {
			$time = is_file( $file ) && ! is_link( $file ) && self::is_file( basename( $file ) ) ? @filemtime( $file ) : false; // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
			if ( false !== $time && $time < time() - $age ) {
				wp_delete_file( $file );
			}
		}
	}

	/**
	 * Removes a file when the request ends, also when it ends with a fatal error.
	 *
	 * @param string $file Full path.
	 */
	public static function drop_at_end( $file ) {
		register_shutdown_function(
			static function () use ( $file ) {
				if ( is_file( $file ) && self::is_file( basename( $file ) ) ) {
					@unlink( $file ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.unlink_unlink
				}
			}
		);
	}

	/**
	 * Removes what broken-off requests left in the places the connector writes to by itself: old
	 * test files in the upload folder and old working folders in wp-content. The shared temporary
	 * folder of the server is left alone; other sites keep their folders there.
	 */
	public static function sweep() {
		$uploads = wp_upload_dir( null, false );
		if ( ! empty( $uploads['basedir'] ) && is_dir( $uploads['basedir'] ) ) {
			self::drop_old( $uploads['basedir'], 'lhc-test-*.php' );
		}
		$content = untrailingslashit( wp_normalize_path( WP_CONTENT_DIR ) );
		$backup  = get_option( 'lhc_backup', array() );
		$in_use  = is_array( $backup ) && isset( $backup['dir'] ) ? wp_normalize_path( (string) $backup['dir'] ) : '';
		foreach ( (array) glob( $content . '/lhc-backup-*', GLOB_ONLYDIR ) as $dir ) {
			$dir = wp_normalize_path( (string) $dir );
			if ( $dir === $in_use || is_link( $dir ) || ! self::is_dir( basename( $dir ) ) || ! self::is_stale( $dir ) ) {
				continue;
			}
			foreach ( (array) scandir( $dir ) as $name ) {
				if ( '.' !== $name && '..' !== $name && is_file( $dir . '/' . $name ) ) {
					wp_delete_file( $dir . '/' . $name );
				}
			}
			@rmdir( $dir ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.file_system_operations_rmdir -- a folder with something else in it stays.
		}
	}
}
