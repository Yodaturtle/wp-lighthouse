<?php
/**
 * Hands the folder of an installed plugin or theme to Lighthouse as an archive, in pieces: the
 * archive is built once, read piece by piece and removed afterwards.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Archives of installed plugins and themes for Lighthouse.
 */
class LHC_Pack {

	const OPTION = 'lhc_packs';

	/**
	 * How long an archive waits to be read, how large a folder may be, and the size of a piece.
	 */
	const TTL       = HOUR_IN_SECONDS;
	const MAX_FILES = 20000;
	const MAX_BYTES = 536870912;
	const CHUNK     = 786432;

	/**
	 * Builds the archive of a plugin or theme.
	 *
	 * @param array $args kind (plugin or theme), file of the plugin or slug of the theme.
	 * @return array|WP_Error id, name, size, sha256, files, chunk.
	 */
	public static function start( array $args ) {
		self::prune();
		if ( ! class_exists( 'ZipArchive' ) ) {
			return new WP_Error( 'lhc_zip', __( 'The site cannot build archives: the ZIP extension of PHP is missing.', 'lighthouse-connector' ) );
		}
		$source = self::source( $args );
		if ( is_wp_error( $source ) ) {
			return $source;
		}
		list( $path, $name ) = $source;
		$id                  = strtolower( wp_generate_password( 32, false, false ) );
		$target              = trailingslashit( get_temp_dir() ) . 'lhc-pack-' . $id . '.zip';
		$zip                 = new ZipArchive();
		if ( true !== $zip->open( $target, ZipArchive::CREATE | ZipArchive::OVERWRITE ) ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		$files = 0;
		$bytes = 0;
		if ( is_file( $path ) ) {
			$zip->addFile( $path, basename( $path ) );
			$files = 1;
		} else {
			$items = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $path, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::LEAVES_ONLY );
			foreach ( $items as $item ) {
				// Links are left out: the archive holds what lies in the folder itself.
				if ( $item->isLink() || ! $item->isFile() || ! $item->isReadable() ) {
					continue;
				}
				++$files;
				$bytes += $item->getSize();
				if ( $files > self::MAX_FILES || $bytes > self::MAX_BYTES ) {
					$zip->close();
					wp_delete_file( $target );
					return new WP_Error( 'lhc_size', __( 'The folder is too large to be handed over as an archive.', 'lighthouse-connector' ) );
				}
				$zip->addFile( $item->getPathname(), $name . '/' . str_replace( '\\', '/', substr( $item->getPathname(), strlen( $path ) + 1 ) ) );
			}
		}
		if ( ! $files || ! $zip->close() || ! is_file( $target ) ) {
			if ( is_file( $target ) ) {
				wp_delete_file( $target );
			}
			return new WP_Error( 'lhc_tmp', __( 'The archive could not be written.', 'lighthouse-connector' ) );
		}
		$packs        = self::all();
		$packs[ $id ] = array(
			'path'    => $target,
			'size'    => (int) filesize( $target ),
			'expires' => time() + self::TTL,
			'slot'    => LHC_State::slot(),
		);
		update_option( self::OPTION, $packs, false );
		return array(
			'id'     => $id,
			'name'   => $name . '.zip',
			'size'   => $packs[ $id ]['size'],
			'sha256' => (string) hash_file( 'sha256', $target ),
			'files'  => $files,
			'chunk'  => self::CHUNK,
		);
	}

	/**
	 * One piece of an archive.
	 *
	 * @param array $args id, offset.
	 * @return array|WP_Error offset, data (base64), eof.
	 */
	public static function read( array $args ) {
		$pack = self::find( $args );
		if ( is_wp_error( $pack ) ) {
			return $pack;
		}
		$offset = isset( $args['offset'] ) ? (int) $args['offset'] : -1;
		if ( $offset < 0 || $offset > $pack['size'] ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		// phpcs:disable WordPress.WP.AlternativeFunctions -- a part of a local file is read, which WP_Filesystem cannot do.
		$handle = fopen( $pack['path'], 'rb' );
		if ( ! $handle ) {
			return new WP_Error( 'lhc_tmp', __( 'The archive is no longer there.', 'lighthouse-connector' ) );
		}
		fseek( $handle, $offset );
		$data = $offset < $pack['size'] ? fread( $handle, self::CHUNK ) : '';
		fclose( $handle );
		// phpcs:enable
		$data = false === $data ? '' : $data;
		return array(
			'offset' => $offset,
			'data'   => base64_encode( $data ), // phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode -- binary content in a JSON answer.
			'eof'    => $offset + strlen( $data ) >= $pack['size'],
			'quiet'  => true,
		);
	}

	/**
	 * Removes an archive once it was read, or when it is not wanted any more.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	public static function end( array $args ) {
		$pack = self::find( $args );
		if ( is_wp_error( $pack ) ) {
			return $pack;
		}
		self::drop( (string) $args['id'] );
		return array( 'removed' => true );
	}

	/**
	 * Removes archives nobody fetched in time.
	 */
	public static function prune() {
		foreach ( self::all() as $id => $pack ) {
			if ( ! is_array( $pack ) || empty( $pack['expires'] ) || (int) $pack['expires'] < time() ) {
				self::drop( (string) $id );
			}
		}
	}

	/**
	 * Removes all archives, for example when the connector goes.
	 */
	public static function clear() {
		foreach ( array_keys( self::all() ) as $id ) {
			self::drop( (string) $id );
		}
	}

	/**
	 * The folder or file to pack and the name of the archive.
	 *
	 * @param array $args kind, file or slug.
	 * @return array|WP_Error path and name.
	 */
	private static function source( array $args ) {
		$kind = isset( $args['kind'] ) ? (string) $args['kind'] : '';
		if ( 'theme' === $kind ) {
			$slug  = isset( $args['slug'] ) ? (string) $args['slug'] : '';
			$theme = '' !== $slug ? wp_get_theme( $slug ) : null;
			if ( ! $theme || ! $theme->exists() || $theme->get_stylesheet() !== $slug ) {
				return new WP_Error( 'lhc_not_found', __( 'The theme is not installed.', 'lighthouse-connector' ) );
			}
			return array( untrailingslashit( $theme->get_stylesheet_directory() ), $slug );
		}
		if ( 'plugin' !== $kind ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		$file = isset( $args['file'] ) ? (string) $args['file'] : '';
		// Only what WordPress lists as installed is packed; the name is never used as a path of its own.
		if ( '' === $file || ! isset( get_plugins()[ $file ] ) ) {
			return new WP_Error( 'lhc_not_found', __( 'The plugin is not installed.', 'lighthouse-connector' ) );
		}
		$folder = dirname( $file );
		if ( '.' === $folder ) {
			return array( WP_PLUGIN_DIR . '/' . $file, basename( $file, '.php' ) );
		}
		return array( WP_PLUGIN_DIR . '/' . $folder, $folder );
	}

	/**
	 * The archive a command names, if it belongs to the connection in use.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function find( array $args ) {
		$id    = isset( $args['id'] ) ? (string) $args['id'] : '';
		$packs = self::all();
		if ( ! preg_match( '/^[a-z0-9]{32}$/', $id ) || ! isset( $packs[ $id ] ) || (int) $packs[ $id ]['slot'] !== (int) LHC_State::slot()
			|| (int) $packs[ $id ]['expires'] < time() || ! is_file( $packs[ $id ]['path'] ) ) {
			return new WP_Error( 'lhc_not_found', __( 'The archive is no longer there.', 'lighthouse-connector' ) );
		}
		return $packs[ $id ];
	}

	/**
	 * The archives that wait to be read.
	 *
	 * @return array
	 */
	private static function all() {
		$packs = get_option( self::OPTION, array() );
		return is_array( $packs ) ? $packs : array();
	}

	/**
	 * Forgets an archive and deletes its file.
	 *
	 * @param string $id Archive.
	 */
	private static function drop( $id ) {
		$packs = self::all();
		if ( ! isset( $packs[ $id ] ) ) {
			return;
		}
		$path = isset( $packs[ $id ]['path'] ) ? (string) $packs[ $id ]['path'] : '';
		// Only files this class wrote are deleted, whatever the stored path says.
		if ( '' !== $path && 0 === strpos( basename( $path ), 'lhc-pack-' ) && '.zip' === substr( $path, -4 ) && is_file( $path ) ) {
			wp_delete_file( $path );
		}
		unset( $packs[ $id ] );
		update_option( self::OPTION, $packs, false );
	}
}
