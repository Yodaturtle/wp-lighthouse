<?php
/**
 * Where the backup comes from: uploaded in pieces, a file in the wp-content folder, a link to a
 * shared file or an FTP address. Split archives (name.zip.001, .002, …) are put together first.
 *
 * @package LighthouseRestore
 */

defined( 'ABSPATH' ) || exit;

/**
 * Runs in the backend, for administrators only.
 */
class LHR_Source {

	const PIECE  = 8388608;   // bytes per uploaded piece at most
	const FETCH  = 33554432;  // bytes per download step
	const JOIN   = 67108864;  // bytes joined per step
	const BUDGET = 15;

	/**
	 * The size of one uploaded piece this server takes.
	 *
	 * @return int
	 */
	public static function piece_size() {
		$limit = min( wp_convert_hr_to_bytes( (string) ini_get( 'post_max_size' ) ), wp_max_upload_size() );
		return max( 262144, min( self::PIECE, (int) $limit - 65536 ) );
	}

	/**
	 * Appends a piece to an uploaded file. Pieces arrive in order.
	 *
	 * @param array  $state  State.
	 * @param string $name   File name.
	 * @param int    $offset Where the piece belongs.
	 * @param string $data   Piece.
	 * @return int|WP_Error Size so far.
	 */
	public static function upload( array &$state, $name, $offset, $data ) {
		if ( 'source' !== $state['status'] ) {
			return new WP_Error( 'lhr_state', __( 'The restore has already started.', 'lighthouse-restore' ) );
		}
		$path = $state['dir'] . '/in/' . LHR_Work::safe_file( $name );
		clearstatcache( true, $path );
		$have = is_file( $path ) ? (int) filesize( $path ) : 0;
		if ( $offset !== $have || strlen( $data ) > self::PIECE ) {
			return new WP_Error( 'lhr_order', __( 'The pieces of the file did not arrive in order.', 'lighthouse-restore' ) );
		}
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- own folder.
		if ( strlen( $data ) !== (int) file_put_contents( $path, $data, FILE_APPEND | LOCK_EX ) ) {
			return new WP_Error( 'lhr_write', __( 'The file cannot be written here.', 'lighthouse-restore' ) );
		}
		$state['source'] = array(
			'kind' => 'upload',
		);
		return $have + strlen( $data );
	}

	/**
	 * Backup files lying directly in the wp-content folder.
	 *
	 * @return array[]
	 */
	public static function candidates() {
		$out = array();
		foreach ( (array) glob( LHR_Work::base() . '*' ) as $path ) {
			$name = basename( (string) $path );
			if ( ! is_file( $path ) || ! preg_match( '/\.zip(\.\d{3})?$/i', $name ) ) {
				continue;
			}
			$out[] = array(
				'name' => $name,
				'size' => (int) filesize( $path ),
				'time' => (int) filemtime( $path ),
			);
		}
		return $out;
	}

	/**
	 * Takes a file of the wp-content folder; the first part of a split archive brings the others.
	 *
	 * @param array  $state State.
	 * @param string $name  File name.
	 * @return true|WP_Error
	 */
	public static function pick( array &$state, $name ) {
		$name = basename( (string) $name );
		$path = LHR_Work::base() . $name;
		if ( ! preg_match( '/\.zip(\.\d{3})?$/i', $name ) || ! is_file( $path ) || wp_normalize_path( (string) realpath( $path ) ) !== $path ) {
			return new WP_Error( 'lhr_pick', __( 'The file is not there.', 'lighthouse-restore' ) );
		}
		$parts = array( $path );
		if ( preg_match( '/^(.*)\.\d{3}$/', $name, $m ) ) {
			$parts = array();
			for ( $n = 1; is_file( LHR_Work::base() . $m[1] . sprintf( '.%03d', $n ) ); $n++ ) {
				$parts[] = LHR_Work::base() . $m[1] . sprintf( '.%03d', $n );
			}
			if ( ! $parts ) {
				return new WP_Error( 'lhr_parts', __( 'The first part of the split archive is missing.', 'lighthouse-restore' ) );
			}
		}
		$state['source'] = array(
			'kind'  => 'folder',
			'path'  => $parts[0],
			'parts' => $parts,
		);
		return true;
	}

	/**
	 * The address a share link delivers the file itself under.
	 *
	 * @param string $url Link.
	 * @return string
	 */
	public static function direct_url( $url ) {
		$url = trim( (string) $url );
		// Google Drive: …/file/d/<id>/… or …?id=<id>.
		if ( preg_match( '#^https://drive\.google\.com/(?:file/d/([\w-]+)|(?:open|uc)\?(?:.*&)?id=([\w-]+))#', $url, $m ) ) {
			$id = '' !== $m[1] ? $m[1] : $m[2];
			return 'https://drive.usercontent.google.com/download?id=' . rawurlencode( $id ) . '&export=download&confirm=t';
		}
		// SharePoint and OneDrive for work or school: download=1 instead of the preview.
		if ( preg_match( '#^https://[a-z0-9-]+(?:-my)?\.sharepoint\.com/#i', $url ) ) {
			return add_query_arg( 'download', '1', remove_query_arg( 'download', $url ) );
		}
		// Box: …/s/<id> gives the file under …/shared/static/<id>.
		if ( preg_match( '#^(https://(?:[a-z0-9-]+\.)*box\.com)/s/([A-Za-z0-9]+)/?(?:[?\#].*)?$#i', $url, $m ) ) {
			return $m[1] . '/shared/static/' . $m[2];
		}
		// Seafile: …/f/<token>/ with dl=1.
		if ( preg_match( '#^(https?://[^?\#]+/f/[A-Za-z0-9]+)/?(?:[?\#].*)?$#', $url, $m ) ) {
			return $m[1] . '/?dl=1';
		}
		// Nextcloud and ownCloud: …/s/<token> gives the file under …/s/<token>/download.
		if ( preg_match( '#^(https?://[^?\#]+/s/[A-Za-z0-9]+)/?(?:[?\#].*)?$#', $url, $m ) ) {
			return $m[1] . '/download';
		}
		// Dropbox: dl=1 instead of the preview.
		if ( preg_match( '#^https://(?:www\.)?dropbox\.com/#', $url ) ) {
			return add_query_arg( 'dl', '1', remove_query_arg( 'dl', $url ) );
		}
		return $url;
	}

	/**
	 * Downloads the next part of a linked file. Servers that answer ranges are read in steps;
	 * others in one go.
	 *
	 * @param array  $state State.
	 * @param string $url   Link (only with the first step).
	 * @return array|WP_Error have, size, done.
	 */
	public static function fetch( array &$state, $url ) {
		if ( '' !== $url ) {
			if ( preg_match( '#^https://(?:1drv\.ms|onedrive\.live\.com)/#i', trim( (string) $url ) ) ) {
				return new WP_Error( 'lhr_url', __( 'Links of a personal OneDrive do not deliver the file itself. Please download the file and upload it here.', 'lighthouse-restore' ) );
			}
			$direct = self::direct_url( $url );
			$valid  = self::is_ftp( $direct ) ? self::valid_ftp( $direct ) : wp_http_validate_url( $direct );
			if ( ! $valid ) {
				return new WP_Error( 'lhr_url', __( 'The link is not a valid address.', 'lighthouse-restore' ) );
			}
			$state['source'] = array(
				'kind' => 'link',
				'url'  => $direct,
				'have' => 0,
				'size' => 0,
			);
			$path            = $state['dir'] . '/in/download.zip';
			if ( is_file( $path ) ) {
				unlink( $path ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
			}
		}
		$source = &$state['source'];
		if ( empty( $source['url'] ) ) {
			return new WP_Error( 'lhr_url', __( 'The link is not a valid address.', 'lighthouse-restore' ) );
		}
		$path = $state['dir'] . '/in/download.zip';
		$part = $state['dir'] . '/in/download.part';
		if ( function_exists( 'set_time_limit' ) ) {
			@set_time_limit( 0 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed everywhere.
		}
		if ( self::is_ftp( $source['url'] ) ) {
			return self::fetch_ftp( $source, $part, $path );
		}
		$end      = $source['have'] + self::FETCH - 1;
		$response = wp_safe_remote_get(
			$source['url'],
			array(
				'timeout'  => 300,
				'stream'   => true,
				'filename' => $part,
				'headers'  => array( 'Range' => 'bytes=' . $source['have'] . '-' . $end ),
			)
		);
		if ( is_wp_error( $response ) ) {
			return new WP_Error( 'lhr_fetch', sprintf( /* translators: %s: error */ __( 'The file could not be downloaded: %s', 'lighthouse-restore' ), $response->get_error_message() ) );
		}
		$code = (int) wp_remote_retrieve_response_code( $response );
		$type = (string) wp_remote_retrieve_header( $response, 'content-type' );
		if ( ( 200 !== $code && 206 !== $code ) || false !== stripos( $type, 'text/html' ) ) {
			wp_delete_file( $part );
			return new WP_Error( 'lhr_fetch', __( 'The link does not deliver the file itself. Please check that it is shared for everyone with the link.', 'lighthouse-restore' ) );
		}
		$got = is_file( $part ) ? (int) filesize( $part ) : 0;
		if ( 200 === $code ) {
			// The whole file at once.
			rename( $part, $path ); // phpcs:ignore WordPress.WP.AlternativeFunctions.rename_rename
			$source['have'] = $got;
			$source['size'] = $got;
		} else {
			$range = (string) wp_remote_retrieve_header( $response, 'content-range' );
			if ( preg_match( '#/(\d+)$#', $range, $m ) ) {
				$source['size'] = (int) $m[1];
			}
			// phpcs:disable WordPress.WP.AlternativeFunctions -- pieces are appended to a local file.
			$in  = fopen( $part, 'rb' );
			$out = fopen( $path, 'ab' );
			if ( ! $in || ! $out || false === stream_copy_to_stream( $in, $out ) ) {
				return new WP_Error( 'lhr_write', __( 'The file cannot be written here.', 'lighthouse-restore' ) );
			}
			fclose( $in );
			fclose( $out );
			// phpcs:enable
			wp_delete_file( $part );
			$source['have'] += $got;
		}
		return array(
			'have' => $source['have'],
			'size' => $source['size'],
			'done' => $source['size'] > 0 && $source['have'] >= $source['size'],
		);
	}

	/**
	 * Whether the address is an FTP address.
	 *
	 * @param string $url Address.
	 * @return bool
	 */
	private static function is_ftp( $url ) {
		return (bool) preg_match( '#^ftps?://#i', (string) $url );
	}

	/**
	 * Checks an FTP address: host, path to a file, and a host outside the local network like for
	 * web addresses.
	 *
	 * @param string $url Address.
	 * @return bool
	 */
	private static function valid_ftp( $url ) {
		$parts = wp_parse_url( $url );
		if ( empty( $parts['host'] ) || empty( $parts['path'] ) || '/' === substr( $parts['path'], -1 ) ) {
			return false;
		}
		if ( ! function_exists( 'curl_init' ) ) {
			return false;
		}
		return (bool) wp_http_validate_url( 'http://' . $parts['host'] . '/' );
	}

	/**
	 * The address without user name and password, for what is kept after the download.
	 *
	 * @param string $url Address.
	 * @return string
	 */
	private static function without_credentials( $url ) {
		return (string) preg_replace( '#^([a-z]+://)[^/@]*@#i', '$1', (string) $url );
	}

	/**
	 * A cURL handle for an FTP address: only FTP and FTPS, with TLS where the server offers it.
	 *
	 * @param string $url Address.
	 * @return resource|CurlHandle
	 */
	private static function ftp_handle( $url ) {
		$ch = curl_init( $url ); // phpcs:ignore WordPress.WP.AlternativeFunctions.curl_curl_init -- FTP is not covered by the HTTP API.
		// phpcs:disable WordPress.WP.AlternativeFunctions.curl_curl_setopt
		$protocols = CURLPROTO_FTP | CURLPROTO_FTPS;
		curl_setopt( $ch, CURLOPT_PROTOCOLS, $protocols );
		if ( defined( 'CURLOPT_REDIR_PROTOCOLS' ) ) {
			curl_setopt( $ch, CURLOPT_REDIR_PROTOCOLS, $protocols );
		}
		curl_setopt( $ch, CURLOPT_FOLLOWLOCATION, false );
		curl_setopt( $ch, CURLOPT_CONNECTTIMEOUT, 30 );
		curl_setopt( $ch, CURLOPT_TIMEOUT, 300 );
		curl_setopt( $ch, CURLOPT_FAILONERROR, true );
		curl_setopt( $ch, CURLOPT_SSL_VERIFYPEER, true );
		curl_setopt( $ch, CURLOPT_SSL_VERIFYHOST, 2 );
		if ( 0 === stripos( $url, 'ftp://' ) ) {
			curl_setopt( $ch, CURLOPT_USE_SSL, CURLUSESSL_TRY );
		}
		// phpcs:enable
		return $ch;
	}

	/**
	 * Downloads the next part of a file from an FTP server: the size first, then in steps from
	 * where the last step ended.
	 *
	 * @param array  $source Source of the state.
	 * @param string $part   Temporary file of this step.
	 * @param string $path   File the steps are added to.
	 * @return array|WP_Error have, size, done.
	 */
	private static function fetch_ftp( array &$source, $part, $path ) {
		// phpcs:disable WordPress.WP.AlternativeFunctions -- FTP is not covered by the HTTP API; pieces are appended to a local file.
		if ( 0 === (int) $source['size'] && 0 === (int) $source['have'] ) {
			$ch = self::ftp_handle( $source['url'] );
			curl_setopt( $ch, CURLOPT_NOBODY, true );
			curl_setopt( $ch, CURLOPT_RETURNTRANSFER, true );
			$ok   = curl_exec( $ch );
			$size = (int) curl_getinfo( $ch, CURLINFO_CONTENT_LENGTH_DOWNLOAD );
			$err  = curl_error( $ch );
			curl_close( $ch );
			if ( false === $ok ) {
				return new WP_Error( 'lhr_fetch', sprintf( /* translators: %s: error */ __( 'The file could not be downloaded: %s', 'lighthouse-restore' ), self::without_credentials( $err ) ) );
			}
			$source['size'] = max( 0, $size );
		}
		$out = fopen( $part, 'wb' );
		if ( ! $out ) {
			return new WP_Error( 'lhr_write', __( 'The file cannot be written here.', 'lighthouse-restore' ) );
		}
		$ch = self::ftp_handle( $source['url'] );
		curl_setopt( $ch, CURLOPT_FILE, $out );
		if ( $source['size'] > 0 ) {
			curl_setopt( $ch, CURLOPT_RANGE, $source['have'] . '-' . min( $source['size'] - 1, $source['have'] + self::FETCH - 1 ) );
		}
		$ok  = curl_exec( $ch );
		$err = curl_error( $ch );
		curl_close( $ch );
		fclose( $out );
		if ( false === $ok ) {
			wp_delete_file( $part );
			return new WP_Error( 'lhr_fetch', sprintf( /* translators: %s: error */ __( 'The file could not be downloaded: %s', 'lighthouse-restore' ), self::without_credentials( $err ) ) );
		}
		$got = (int) filesize( $part );
		$in  = fopen( $part, 'rb' );
		$all = fopen( $path, 0 === (int) $source['have'] ? 'wb' : 'ab' );
		if ( ! $in || ! $all || false === stream_copy_to_stream( $in, $all ) ) {
			return new WP_Error( 'lhr_write', __( 'The file cannot be written here.', 'lighthouse-restore' ) );
		}
		fclose( $in );
		fclose( $all );
		// phpcs:enable
		wp_delete_file( $part );
		$source['have'] += $got;
		if ( 0 === (int) $source['size'] ) {
			$source['size'] = $source['have'];
		}
		if ( 0 === $got && $source['have'] < $source['size'] ) {
			return new WP_Error( 'lhr_fetch', __( 'The server ended the download early.', 'lighthouse-restore' ) );
		}
		$done = $source['have'] >= $source['size'];
		if ( $done ) {
			$source['url'] = self::without_credentials( $source['url'] );
		}
		return array(
			'have' => $source['have'],
			'size' => $source['size'],
			'done' => $done,
		);
	}

	/**
	 * The files the backup consists of, in order.
	 *
	 * @param array $state State.
	 * @return string[]|null
	 */
	public static function parts( array $state ) {
		switch ( $state['source']['kind'] ?? '' ) {
			case 'folder':
				return (array) $state['source']['parts'];
			case 'link':
				return array( $state['dir'] . '/in/download.zip' );
			case 'upload':
				$files = array();
				foreach ( (array) glob( $state['dir'] . '/in/*' ) as $path ) {
					$files[] = (string) $path;
				}
				return $files ? LHR_Work::ordered_parts( $files ) : null;
		}
		return null;
	}

	/**
	 * Puts a split archive together, a part of it per step; a single file is used as it is.
	 *
	 * @param array $state State.
	 * @return array|WP_Error done, have, size.
	 */
	public static function join( array &$state ) {
		$parts = self::parts( $state );
		if ( ! $parts ) {
			return new WP_Error( 'lhr_parts', __( 'The parts of the split archive do not fit together.', 'lighthouse-restore' ) );
		}
		if ( 1 === count( $parts ) ) {
			$state['bundle'] = $parts[0];
			return array(
				'done' => true,
				'have' => (int) filesize( $parts[0] ),
				'size' => (int) filesize( $parts[0] ),
			);
		}
		$size = 0;
		foreach ( $parts as $part ) {
			$size += (int) filesize( $part );
		}
		$target = $state['dir'] . '/joined.zip';
		$join   = isset( $state['join'] ) ? $state['join'] : array(
			'part'   => 0,
			'offset' => 0,
			'have'   => 0,
		);
		if ( 0 === $join['have'] && is_file( $target ) ) {
			unlink( $target ); // phpcs:ignore WordPress.WP.AlternativeFunctions.unlink_unlink
		}
		$start = microtime( true );
		// phpcs:disable WordPress.WP.AlternativeFunctions -- parts are copied into a local file.
		$out = fopen( $target, 'ab' );
		while ( $out && $join['part'] < count( $parts ) && microtime( true ) - $start < self::BUDGET ) {
			$in = fopen( $parts[ $join['part'] ], 'rb' );
			if ( ! $in ) {
				break;
			}
			fseek( $in, $join['offset'] );
			$copied = (int) stream_copy_to_stream( $in, $out, self::JOIN );
			$eof    = feof( $in ) || ftell( $in ) >= filesize( $parts[ $join['part'] ] );
			fclose( $in );
			$join['offset'] += $copied;
			$join['have']   += $copied;
			if ( $eof ) {
				++$join['part'];
				$join['offset'] = 0;
			}
		}
		if ( $out ) {
			fclose( $out );
		}
		// phpcs:enable
		$state['join'] = $join;
		$done          = $join['part'] >= count( $parts );
		if ( $done ) {
			$state['bundle'] = $target;
			if ( 'folder' !== $state['source']['kind'] ) {
				foreach ( $parts as $part ) {
					wp_delete_file( $part );
				}
			}
		}
		return array(
			'done' => $done,
			'have' => $join['have'],
			'size' => $size,
		);
	}

	/**
	 * What the backup is of, and whether it needs a password.
	 *
	 * @param array $state State.
	 * @return array|WP_Error
	 */
	public static function inspect( array &$state ) {
		if ( empty( $state['bundle'] ) || ! is_file( $state['bundle'] ) ) {
			return new WP_Error( 'lhr_bundle', __( 'The backup file is missing.', 'lighthouse-restore' ) );
		}
		$zip = new ZipArchive();
		if ( true !== $zip->open( $state['bundle'] ) ) {
			return new WP_Error( 'lhr_zip', __( 'The file is not a readable ZIP archive.', 'lighthouse-restore' ) );
		}
		$db    = $zip->statName( LHR_Work::entry_of( $zip, 'database' ) );
		$files = $zip->statName( LHR_Work::entry_of( $zip, 'files' ) );
		if ( ! $db || ! $files ) {
			$zip->close();
			return new WP_Error( 'lhr_kind', __( 'The file is not a Lighthouse backup: it must hold database.zip and files.zip.', 'lighthouse-restore' ) );
		}
		$raw = $zip->getFromName( 'lighthouse-backup.json' );
		$zip->close();
		$facts     = is_string( $raw ) ? json_decode( $raw, true ) : null;
		$facts     = is_array( $facts ) ? $facts : array();
		$encrypted = ! empty( $db['encryption_method'] ) || ! empty( $files['encryption_method'] );
		if ( $encrypted && ( ! method_exists( 'ZipArchive', 'isEncryptionMethodSupported' ) || ! ZipArchive::isEncryptionMethodSupported( ZipArchive::EM_AES_256, false ) ) ) {
			return new WP_Error( 'lhr_aes', __( 'This server cannot open encrypted archives (AES-256 in the ZIP extension of PHP). Please download the backup decrypted from Lighthouse.', 'lighthouse-restore' ) );
		}
		$state['facts']     = array(
			'name'         => (string) ( $facts['name'] ?? '' ),
			'url'          => (string) ( $facts['url'] ?? ( $facts['site']['home'] ?? '' ) ),
			'created_at'   => (int) ( $facts['created_at'] ?? 0 ),
			'db_sha256'    => preg_match( '/^[a-f0-9]{64}$/', (string) ( $facts['db_sha256'] ?? '' ) ) ? (string) $facts['db_sha256'] : '',
			'files_sha256' => preg_match( '/^[a-f0-9]{64}$/', (string) ( $facts['files_sha256'] ?? '' ) ) ? (string) $facts['files_sha256'] : '',
		);
		$state['encrypted'] = $encrypted;
		$state['sizes']     = array(
			'database' => (int) $db['size'],
			'files'    => (int) $files['size'],
		);
		$state['status']    = 'ready';
		return array(
			'name'       => $state['facts']['name'],
			'url'        => $state['facts']['url'],
			'created_at' => $state['facts']['created_at'],
			'size'       => (int) $db['size'] + (int) $files['size'],
			'encrypted'  => $encrypted,
			'home'       => untrailingslashit( home_url() ),
		);
	}

	/**
	 * Checks the password, takes the options and hands the restore to the step endpoint.
	 *
	 * @param array  $state    State.
	 * @param string $password Password of an encrypted backup.
	 * @param array  $options  exact, drop_source, drop_plugin.
	 * @return string|WP_Error Token for the step endpoint.
	 */
	public static function start( array &$state, $password, array $options ) {
		global $wpdb;
		if ( 'ready' !== $state['status'] ) {
			return new WP_Error( 'lhr_state', __( 'The backup has not been checked yet.', 'lighthouse-restore' ) );
		}
		if ( $state['encrypted'] ) {
			$zip = new ZipArchive();
			if ( '' === $password || true !== $zip->open( $state['bundle'] ) ) {
				return new WP_Error( 'lhr_password', __( 'Please enter the password of the backup.', 'lighthouse-restore' ) );
			}
			$zip->setPassword( $password );
			$in   = $zip->getStream( LHR_Work::entry_of( $zip, 'database' ) );
			$head = $in ? fread( $in, 4 ) : false; // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fread
			if ( $in ) {
				fclose( $in ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_fclose
			}
			$zip->close();
			if ( "PK\x03\x04" !== $head ) {
				return new WP_Error( 'lhr_password', __( 'The password does not fit this backup.', 'lighthouse-restore' ) );
			}
			$state['password'] = $password;
		}
		$free = function_exists( 'disk_free_space' ) ? (float) @disk_free_space( WP_CONTENT_DIR ) : 0.0; // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged
		$need = ( $state['sizes']['database'] + $state['sizes']['files'] ) * 2.5;
		if ( $free > 0 && $free < $need ) {
			/* translators: 1: space needed, 2: space free */
			return new WP_Error( 'lhr_space', sprintf( __( 'Not enough disk space: about %1$s needed, %2$s free.', 'lighthouse-restore' ), size_format( $need ), size_format( $free ) ) );
		}
		$token                = bin2hex( random_bytes( 24 ) );
		$state               += array(
			'extracted' => array(),
			'from'      => array(),
			'to'        => array(),
		);
		$state['to']          = array(
			'prefix'  => $wpdb->prefix,
			'home'    => untrailingslashit( home_url() ),
			'siteurl' => untrailingslashit( site_url() ),
			'root'    => untrailingslashit( wp_normalize_path( (string) realpath( ABSPATH ) ) ),
		);
		$state['token']       = hash( 'sha256', $token );
		$state['status']      = 'running';
		$state['phase']       = 'extract';
		$state['expires']     = time() + LHR_Work::TTL;
		$state['exact']       = ! empty( $options['exact'] );
		$state['drop_source'] = ! empty( $options['drop_source'] ) && 'folder' === ( $state['source']['kind'] ?? '' );
		$state['drop_plugin'] = ! empty( $options['drop_plugin'] );
		foreach ( array( 'entries', 'entry', 'files', 'skipped', 'sql_pos', 'sql_size', 'statements', 'tables', 'rewrite_i', 'rewritten', 'removed', 'dropped' ) as $key ) {
			$state[ $key ] = 0;
		}
		$state['terminator'] = ';';
		$state['rewrite_t']  = array();
		$state['tables_had'] = array();
		$state['created']    = array();
		$state['prune_pos']  = -1;
		$state['cursor']     = null;
		return $token;
	}
}
