<?php
/**
 * The files of the WordPress folder for Lighthouse: listing, reading and writing in pieces,
 * deleting and creating folders. Everything stays inside the folder of WordPress.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * File access for an instance that holds the right "files".
 */
class LHC_Files {

	const OPTION = 'lhc_parts';

	/**
	 * The size of a piece when reading, how many entries a listing names, and how long an
	 * upload that was not finished is kept.
	 */
	const CHUNK       = 786432;
	const MAX_ENTRIES = 5000;
	const TTL         = HOUR_IN_SECONDS;

	/**
	 * The entries of a folder.
	 *
	 * @param array $args path.
	 * @return array|WP_Error
	 */
	public static function listing( array $args ) {
		$at = self::locate( $args, true );
		if ( is_wp_error( $at ) ) {
			return $at;
		}
		if ( ! is_dir( $at['full'] ) ) {
			return new WP_Error( 'lhc_args', __( 'This is not a folder.', 'lighthouse-connector' ) );
		}
		$names = scandir( $at['full'] );
		if ( false === $names ) {
			return new WP_Error( 'lhc_rejected', __( 'The folder cannot be read.', 'lighthouse-connector' ) );
		}
		$entries = array();
		$more    = false;
		foreach ( $names as $name ) {
			// Names that cannot be told in the answer are left out.
			if ( '.' === $name || '..' === $name || ! wp_check_invalid_utf8( $name ) || preg_match( '/[\x00-\x1f\x7f]/', $name ) ) {
				continue;
			}
			// A file in the middle of being written is not shown; one a broken-off request left behind goes.
			if ( LHC_Temp::is_file( $name ) ) {
				$left = $at['full'] . '/' . $name;
				if ( is_file( $left ) && ! is_link( $left ) && LHC_Temp::is_stale( $left ) ) {
					wp_delete_file( $left );
				}
				continue;
			}
			if ( count( $entries ) >= self::MAX_ENTRIES ) {
				$more = true;
				break;
			}
			$full      = $at['full'] . '/' . $name;
			$link      = is_link( $full );
			$dir       = is_dir( $full );
			$entries[] = array(
				'name'     => $name,
				'type'     => $link ? 'link' : ( $dir ? 'dir' : 'file' ),
				'dir'      => $dir,
				'size'     => $dir ? 0 : (int) @filesize( $full ), // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- a file may vanish while the folder is read.
				'mtime'    => (int) @filemtime( $full ), // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
				'perms'    => substr( sprintf( '%o', (int) @fileperms( $full ) ), -4 ), // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
				'writable' => wp_is_writable( $full ),
				'guarded'  => self::guarded( $full, true ),
			);
		}
		return array(
			'path'      => $at['rel'],
			'entries'   => $entries,
			'truncated' => $more,
			'writable'  => wp_is_writable( $at['full'] ),
			'quiet'     => true,
		);
	}

	/**
	 * One piece of a file.
	 *
	 * @param array $args path, offset.
	 * @return array|WP_Error size, mtime, offset, data (base64), eof.
	 */
	public static function read( array $args ) {
		$at = self::locate( $args, true );
		if ( is_wp_error( $at ) ) {
			return $at;
		}
		if ( ! is_file( $at['full'] ) || ! is_readable( $at['full'] ) ) {
			return new WP_Error( 'lhc_rejected', __( 'The file cannot be read.', 'lighthouse-connector' ) );
		}
		$size   = (int) filesize( $at['full'] );
		$offset = isset( $args['offset'] ) ? (int) $args['offset'] : 0;
		if ( $offset < 0 || $offset > $size ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- a part of a local file is read, which WP_Filesystem cannot do.
		$handle = fopen( $at['full'], 'rb' );
		if ( ! $handle ) {
			return new WP_Error( 'lhc_rejected', __( 'The file cannot be read.', 'lighthouse-connector' ) );
		}
		fseek( $handle, $offset );
		$data = $offset < $size ? fread( $handle, self::CHUNK ) : '';
		fclose( $handle );
		// phpcs:enable
		$data = false === $data ? '' : $data;
		$out  = array(
			'size'   => $size,
			'mtime'  => (int) filemtime( $at['full'] ),
			'offset' => $offset,
			'data'   => base64_encode( $data ), // phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode -- binary content in a JSON answer.
			'eof'    => $offset + strlen( $data ) >= $size,
		);
		if ( $offset > 0 ) {
			$out['quiet'] = true;
		} else {
			/* translators: %s: path of a file */
			$out['message'] = sprintf( __( 'Read: %s', 'lighthouse-connector' ), $at['rel'] );
		}
		return $out;
	}

	/**
	 * Takes one piece of a file. The pieces are collected next to the target and take its place
	 * only when the last one arrived and size and hash fit.
	 *
	 * @param array $args path, id, offset, data (base64), last, size, sha256, overwrite, expect.
	 * @return array|WP_Error
	 */
	public static function write( array $args ) {
		self::prune();
		$at = self::locate( $args, false );
		if ( is_wp_error( $at ) ) {
			return $at;
		}
		$id     = isset( $args['id'] ) ? (string) $args['id'] : '';
		$offset = isset( $args['offset'] ) ? (int) $args['offset'] : -1;
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode -- binary content of a JSON command.
		$data = isset( $args['data'] ) && is_string( $args['data'] ) ? base64_decode( $args['data'], true ) : false;
		if ( ! preg_match( '/^[a-z0-9]{32}$/', $id ) || $offset < 0 || false === $data || strlen( $data ) > 2 * self::CHUNK ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		$target = $at['full'];
		if ( self::guarded( $target, false ) ) {
			return new WP_Error( 'lhc_protected', __( 'The files of the connector are not changed this way.', 'lighthouse-connector' ) );
		}
		if ( is_dir( $target ) ) {
			return new WP_Error( 'lhc_conflict', __( 'A folder of this name exists.', 'lighthouse-connector' ) );
		}
		if ( file_exists( $target ) && empty( $args['overwrite'] ) ) {
			return new WP_Error( 'lhc_conflict', __( 'A file of this name exists.', 'lighthouse-connector' ) );
		}
		$part = dirname( $target ) . '/.lhc-part-' . $id;
		// phpcs:disable WordPress.WP.AlternativeFunctions -- pieces are appended to a local file, which WP_Filesystem cannot do.
		$have = is_file( $part ) ? (int) filesize( $part ) : 0;
		if ( 0 === $offset ) {
			$have = 0;
			self::note( $id, $part );
		}
		if ( $offset !== $have ) {
			return new WP_Error( 'lhc_state', __( 'The pieces of the file did not arrive in order.', 'lighthouse-connector' ) );
		}
		$handle = fopen( $part, 0 === $offset ? 'wb' : 'ab' );
		if ( ! $handle || strlen( $data ) !== (int) fwrite( $handle, $data ) ) {
			if ( $handle ) {
				fclose( $handle );
			}
			self::forget( $id );
			return new WP_Error( 'lhc_rejected', __( 'The file cannot be written here.', 'lighthouse-connector' ) );
		}
		fclose( $handle );
		// phpcs:enable
		if ( empty( $args['last'] ) ) {
			return array(
				'received' => $offset + strlen( $data ),
				'quiet'    => true,
			);
		}
		clearstatcache( true, $part );
		$size = isset( $args['size'] ) ? (int) $args['size'] : -1;
		$hash = isset( $args['sha256'] ) ? strtolower( (string) $args['sha256'] ) : '';
		if ( (int) filesize( $part ) !== $size || ! hash_equals( $hash, (string) hash_file( 'sha256', $part ) ) ) {
			self::forget( $id );
			return new WP_Error( 'lhc_signature', __( 'The file did not arrive unchanged. Nothing was saved.', 'lighthouse-connector' ) );
		}
		$existed = is_file( $target );
		$expect  = isset( $args['expect'] ) ? strtolower( (string) $args['expect'] ) : '';
		if ( '' !== $expect && ( ! $existed || ! hash_equals( $expect, (string) hash_file( 'sha256', $target ) ) ) ) {
			self::forget( $id );
			return new WP_Error( 'lhc_conflict', __( 'The file was changed in the meantime. Nothing was saved.', 'lighthouse-connector' ) );
		}
		// A replaced file keeps its rights; a new one gets those WordPress gives its files.
		$mode = $existed ? ( fileperms( $target ) & 0777 ) : ( defined( 'FS_CHMOD_FILE' ) ? FS_CHMOD_FILE : 0644 );
		chmod( $part, $mode ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_chmod
		if ( ! rename( $part, $target ) ) { // phpcs:ignore WordPress.WP.AlternativeFunctions.rename_rename
			self::forget( $id );
			return new WP_Error( 'lhc_rejected', __( 'The file cannot be written here.', 'lighthouse-connector' ) );
		}
		self::forget( $id );
		if ( function_exists( 'wp_opcache_invalidate' ) ) {
			wp_opcache_invalidate( $target, true );
		}
		return array(
			'size'    => $size,
			'mtime'   => (int) filemtime( $target ),
			/* translators: %s: path of a file */
			'message' => sprintf( $existed ? __( 'Replaced: %s', 'lighthouse-connector' ) : __( 'Created: %s', 'lighthouse-connector' ), $at['rel'] ),
		);
	}

	/**
	 * Deletes a file, a link or a folder; a folder with content only when asked to.
	 *
	 * @param array $args path, recursive.
	 * @return array|WP_Error
	 */
	public static function delete( array $args ) {
		$at = self::locate( $args, false );
		if ( is_wp_error( $at ) ) {
			return $at;
		}
		$target = $at['full'];
		if ( '' === $at['rel'] || self::guarded( $target, true ) ) {
			return new WP_Error( 'lhc_protected', __( 'This cannot be deleted: the connector lies here.', 'lighthouse-connector' ) );
		}
		if ( ! file_exists( $target ) && ! is_link( $target ) ) {
			return new WP_Error( 'lhc_missing', __( 'The file is no longer there.', 'lighthouse-connector' ) );
		}
		$removed = 0;
		// phpcs:disable WordPress.WP.AlternativeFunctions -- links are removed as links, which WP_Filesystem does not promise.
		if ( is_link( $target ) || is_file( $target ) ) {
			$removed = unlink( $target ) ? 1 : 0;
		} elseif ( empty( $args['recursive'] ) ) {
			if ( count( (array) scandir( $target ) ) > 2 ) {
				return new WP_Error( 'lhc_state', __( 'The folder is not empty.', 'lighthouse-connector' ) );
			}
			$removed = rmdir( $target ) ? 1 : 0;
		} else {
			$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $target, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::CHILD_FIRST );
			foreach ( $items as $item ) {
				// A link goes as a link; what it points to stays.
				if ( $item->isLink() || ! $item->isDir() ) {
					$removed += unlink( $item->getPathname() ) ? 1 : 0;
				} else {
					$removed += rmdir( $item->getPathname() ) ? 1 : 0;
				}
			}
			$removed += rmdir( $target ) ? 1 : 0;
		}
		// phpcs:enable
		clearstatcache();
		if ( file_exists( $target ) || is_link( $target ) ) {
			return new WP_Error( 'lhc_rejected', __( 'Not everything could be deleted.', 'lighthouse-connector' ) );
		}
		return array(
			'removed' => $removed,
			/* translators: %s: path of a file or folder */
			'message' => sprintf( __( 'Deleted: %s', 'lighthouse-connector' ), $at['rel'] ),
		);
	}

	/**
	 * Creates a folder.
	 *
	 * @param array $args path.
	 * @return array|WP_Error
	 */
	public static function mkdir( array $args ) {
		$at = self::locate( $args, false );
		if ( is_wp_error( $at ) ) {
			return $at;
		}
		if ( '' === $at['rel'] || self::guarded( $at['full'], false ) ) {
			return new WP_Error( 'lhc_protected', __( 'The files of the connector are not changed this way.', 'lighthouse-connector' ) );
		}
		if ( file_exists( $at['full'] ) ) {
			return new WP_Error( 'lhc_conflict', __( 'A file of this name exists.', 'lighthouse-connector' ) );
		}
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_mkdir -- one folder, with the rights WordPress gives its folders.
		if ( ! mkdir( $at['full'], defined( 'FS_CHMOD_DIR' ) ? FS_CHMOD_DIR : 0755 ) ) {
			return new WP_Error( 'lhc_rejected', __( 'The folder cannot be created here.', 'lighthouse-connector' ) );
		}
		return array(
			/* translators: %s: path of a folder */
			'message' => sprintf( __( 'Created: %s', 'lighthouse-connector' ), $at['rel'] ),
		);
	}

	/**
	 * Removes the pieces of uploads that were never finished.
	 *
	 * @param bool $all Also those still in time.
	 */
	public static function prune( $all = false ) {
		$parts = get_option( self::OPTION, array() );
		$parts = is_array( $parts ) ? $parts : array();
		$left  = $parts;
		foreach ( $parts as $id => $part ) {
			if ( $all || ! is_array( $part ) || empty( $part['expires'] ) || (int) $part['expires'] < time() ) {
				$path = is_array( $part ) && isset( $part['path'] ) ? (string) $part['path'] : '';
				// Only files this class wrote are deleted, whatever the stored path says.
				if ( '' !== $path && 0 === strpos( basename( $path ), '.lhc-part-' ) && is_file( $path ) ) {
					wp_delete_file( $path );
				}
				unset( $left[ $id ] );
			}
		}
		if ( $left !== $parts ) {
			update_option( self::OPTION, $left, false );
		}
	}

	/**
	 * Notes where the pieces of an upload are collected.
	 *
	 * @param string $id   Upload.
	 * @param string $path File of the pieces.
	 */
	private static function note( $id, $path ) {
		$parts        = get_option( self::OPTION, array() );
		$parts        = is_array( $parts ) ? $parts : array();
		$parts[ $id ] = array(
			'path'    => $path,
			'expires' => time() + self::TTL,
		);
		update_option( self::OPTION, $parts, false );
	}

	/**
	 * Drops the pieces of an upload.
	 *
	 * @param string $id Upload.
	 */
	private static function forget( $id ) {
		$parts = get_option( self::OPTION, array() );
		$parts = is_array( $parts ) ? $parts : array();
		if ( ! isset( $parts[ $id ] ) ) {
			return;
		}
		$path = isset( $parts[ $id ]['path'] ) ? (string) $parts[ $id ]['path'] : '';
		if ( '' !== $path && 0 === strpos( basename( $path ), '.lhc-part-' ) && is_file( $path ) ) {
			wp_delete_file( $path );
		}
		unset( $parts[ $id ] );
		update_option( self::OPTION, $parts, false );
	}

	/**
	 * The folder of WordPress, the only place this class works in.
	 *
	 * @return string
	 */
	private static function root() {
		return untrailingslashit( wp_normalize_path( (string) realpath( ABSPATH ) ) );
	}

	/**
	 * Whether a path lies in a folder, or is that folder.
	 *
	 * @param string $folder Folder.
	 * @param string $path   Path.
	 * @return bool
	 */
	private static function inside( $folder, $path ) {
		return $path === $folder || 0 === strpos( $path, $folder . '/' );
	}

	/**
	 * Turns the path of a command into a place inside the folder of WordPress. Steps upwards
	 * are refused, and so is everything a link leads out of the folder.
	 *
	 * @param array $args   path, relative to the folder of WordPress.
	 * @param bool  $exists The place has to exist; otherwise its folder has to.
	 * @return array|WP_Error full and rel.
	 */
	private static function locate( array $args, $exists ) {
		$path = isset( $args['path'] ) && is_string( $args['path'] ) ? $args['path'] : '';
		$bad  = new WP_Error( 'lhc_args', __( 'The path is not valid.', 'lighthouse-connector' ) );
		if ( strlen( $path ) > 1000 || false !== strpos( $path, "\0" ) || false !== strpos( $path, '\\' ) ) {
			return $bad;
		}
		$path  = trim( $path, '/' );
		$parts = '' === $path ? array() : explode( '/', $path );
		foreach ( $parts as $part ) {
			if ( '' === $part || '.' === $part || '..' === $part || 0 === strpos( $part, '.lhc-part-' ) ) {
				return $bad;
			}
		}
		$root = self::root();
		$rel  = implode( '/', $parts );
		$full = $root . ( '' === $rel ? '' : '/' . $rel );
		// The folder the place lies in is followed through links; the place itself is not, so a link can be removed as a link.
		$base = $exists ? realpath( $full ) : realpath( dirname( $full ) );
		if ( false === $base ) {
			return new WP_Error( 'lhc_missing', __( 'The file is no longer there.', 'lighthouse-connector' ) );
		}
		$base = untrailingslashit( wp_normalize_path( $base ) );
		if ( ! self::inside( $root, $base ) ) {
			return new WP_Error( 'lhc_rejected', __( 'The path leads out of the folder of WordPress.', 'lighthouse-connector' ) );
		}
		return array(
			'full' => $exists || '' === $rel ? $base : $base . '/' . basename( $full ),
			'rel'  => $rel,
		);
	}

	/**
	 * Whether a place belongs to the connector itself: its folder and the file that loads it
	 * early. For deleting, a folder that contains one of them counts too.
	 *
	 * @param string $full      Place.
	 * @param bool   $ancestors Also folders above the connector.
	 * @return bool
	 */
	private static function guarded( $full, $ancestors ) {
		$full = untrailingslashit( wp_normalize_path( $full ) );
		$own  = array( untrailingslashit( wp_normalize_path( LHC_DIR ) ), wp_normalize_path( LHC_Proxy::loader_path() ) );
		foreach ( $own as $place ) {
			if ( self::inside( $place, $full ) || ( $ancestors && self::inside( $full, $place ) ) ) {
				return true;
			}
		}
		return false;
	}
}
