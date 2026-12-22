<?php
/**
 * Security facts and the file check.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Collects facts about typical attack surfaces of this site and checks its files:
 * WordPress core against the official checksums, and the upload folder for program files.
 * Nothing is changed here. Lighthouse evaluates the facts and shows the findings.
 */
class LHC_Security {

	/**
	 * Checksums of every edition of wp-config-docker.php that the official WordPress Docker image
	 * ships (github.com/docker-library/wordpress, up to 11/2026).
	 */
	const DOCKER_CONFIG = array(
		'00a08e248df8e5370b55456b6bd27e4b',
		'055e66f29524e5828997e79a435b9e8a',
		'12f2b4fc63b9e24c4195c9c19b4a375e',
		'291cc159503d71f9e7e95dcbb3a47245',
		'4a886e704c204336fffdc3c319c310a7',
		'762c3611201b63768ca16116442d7039',
		'7ae632240fb991e46d8ca5db1097340a',
		'7f2ad7b1670129ac911e83b48e6e2775',
		'90bba0eb23adc052431719f60499556d',
		'9a3dbdea203b852a21b5df8a5c357339',
		'be4e2dc15f51e32c7638dd2a4f01fabe',
		'c77a5ddec45d551943ecc5a8a7800be9',
		'ced587d1ac0d9ef2f453013b0ac8bf0e',
		'd2a4798094c5b4ce9281fe6743530ca5',
		'eca2463e947b427a5bbbcc3ba300a9ea',
		'fccd0e5d6c4dc0119721a409dea80bc5',
	);

	const OPTION    = 'lhc_scan';
	const MAX_AGE   = DAY_IN_SECONDS;
	const LIST_SIZE = 25;
	const MAX_FILES = 60000;
	const MAX_TIME  = 20;

	/**
	 * User meta with the time of the last sign-in of an account.
	 */
	const LAST_LOGIN = 'lhc_last_login';

	/**
	 * Option with the time from which sign-ins are noted.
	 */
	const LOGIN_SINCE = 'lhc_login_since';

	/**
	 * Days without a sign-in after which an account that may write counts as unused.
	 */
	const STALE_DAYS = 180;

	/**
	 * Notes sign-ins from now on.
	 */
	public static function init() {
		if ( ! get_option( self::LOGIN_SINCE ) ) {
			update_option( self::LOGIN_SINCE, time(), true );
		}
		add_action( 'wp_login', array( __CLASS__, 'note_login' ), 10, 2 );
	}

	/**
	 * Notes when an account signed in.
	 *
	 * @param string  $login Login name.
	 * @param WP_User $user  Account.
	 */
	public static function note_login( $login, $user ) {
		if ( $user instanceof WP_User ) {
			update_user_meta( $user->ID, self::LAST_LOGIN, time() );
		}
	}

	/**
	 * Accounts that may write content and have not signed in for STALE_DAYS days, counted from
	 * when sign-ins are noted or from when the account was created. Null while sign-ins have not
	 * been noted for that long.
	 *
	 * @return array{days:int,count:int,list:string[]}|null
	 */
	public static function stale_accounts() {
		$since = (int) get_option( self::LOGIN_SINCE, 0 );
		$limit = time() - self::STALE_DAYS * DAY_IN_SECONDS;
		if ( $since <= 0 || $since > $limit ) {
			return null;
		}
		$users = get_users(
			array(
				'capability' => 'edit_posts',
				'exclude'    => LHC_Tech_User::ids(),
				'number'     => 2000,
				'fields'     => array( 'ID', 'user_login', 'user_registered' ),
			)
		);
		$list  = array();
		foreach ( $users as $user ) {
			$last       = (int) get_user_meta( (int) $user->ID, self::LAST_LOGIN, true );
			$registered = (int) strtotime( $user->user_registered . ' UTC' );
			if ( max( $last, $since, $registered ) < $limit ) {
				$list[] = (string) $user->user_login;
			}
		}
		sort( $list );
		return array(
			'days'  => self::STALE_DAYS,
			'count' => count( $list ),
			'list'  => array_slice( $list, 0, self::LIST_SIZE ),
		);
	}

	/**
	 * The drop-ins in wp-content: files WordPress loads before any plugin.
	 *
	 * @return array<int,array{path:string,owner:string,size:int,modified:int}>
	 */
	public static function dropins() {
		if ( ! function_exists( 'get_dropins' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		$out = array();
		foreach ( get_dropins() as $file => $data ) {
			$path  = WP_CONTENT_DIR . '/' . $file;
			$out[] = array(
				'path'     => (string) $file,
				'owner'    => isset( $data['Name'] ) ? (string) $data['Name'] : '',
				'size'     => is_file( $path ) ? (int) filesize( $path ) : 0,
				'modified' => is_file( $path ) ? (int) filemtime( $path ) : 0,
			);
		}
		return $out;
	}

	/**
	 * Yes/no facts. Every value is a boolean, older Lighthouse versions rely on that.
	 *
	 * @return array<string,bool>
	 */
	public static function facts() {
		$routes = rest_get_server()->get_routes();
		$admins = get_users(
			array(
				'role'   => 'administrator',
				'fields' => 'user_login',
			)
		);
		$log    = defined( 'WP_DEBUG' ) && WP_DEBUG && defined( 'WP_DEBUG_LOG' ) && WP_DEBUG_LOG;
		return array(
			'https'              => 'https' === wp_parse_url( home_url(), PHP_URL_SCHEME ),
			/** This filter is documented in wp-includes/class-wp-xmlrpc-server.php */
			'xmlrpc'             => file_exists( ABSPATH . 'xmlrpc.php' ) && (bool) apply_filters( 'xmlrpc_enabled', true ),
			'app_passwords'      => function_exists( 'wp_is_application_passwords_available' ) && wp_is_application_passwords_available(),
			'file_editor'        => ! ( defined( 'DISALLOW_FILE_EDIT' ) && DISALLOW_FILE_EDIT ) && wp_is_file_mod_allowed( 'lighthouse_inventory' ) && ! LHC_Harden::is_on( 'file_editor' ),
			'debug_display'      => defined( 'WP_DEBUG' ) && WP_DEBUG && ( ! defined( 'WP_DEBUG_DISPLAY' ) || WP_DEBUG_DISPLAY ),
			'rest_user_listing'  => isset( $routes['/wp/v2/users'] ) && ! LHC_Harden::is_on( 'rest_users' ),
			'open_registration'  => (bool) get_option( 'users_can_register' ),
			'default_admin_name' => in_array( 'admin', $admins, true ),
			// A log in the default place is readable by anyone unless the web server blocks it.
			'debug_log'          => $log && in_array( WP_DEBUG_LOG, array( true, 1, '1', 'true' ), true ),
			'config_writable'    => self::config_writable(),
			'auto_updates_off'   => self::auto_updates_off(),
			// Seen from inside, so that nobody has to ask for these places from outside.
			'author_pages'       => ! LHC_Harden::is_on( 'author_pages' ),
			'config_backup'      => self::config_backup(),
			'php_display_errors' => self::php_display_errors(),
			'exposed_files'      => (bool) self::exposed_files(),
			// What a look from outside would have to ask for like an attacker, seen from inside.
			'debug_log_public'   => self::debug_log_public(),
			'dir_listing'        => self::dir_listing(),
			'dropins'            => (bool) self::dropins(),
			'pingbacks'          => 'open' === get_option( 'default_ping_status' ) && ! LHC_Harden::is_on( 'pingbacks' ),
		) + self::ai_fact() + self::stale_fact();
	}

	/**
	 * Whether accounts that may write have not signed in for a long time; known once sign-ins have
	 * been noted for that long.
	 *
	 * @return array<string,bool>
	 */
	private static function stale_fact() {
		$stale = self::stale_accounts();
		return null === $stale ? array() : array( 'stale_accounts' => $stale['count'] > 0 );
	}

	/**
	 * Whether an AI provider of WordPress is set up and allowed to work; known from WordPress 7.0.
	 *
	 * @return array<string,bool>
	 */
	private static function ai_fact() {
		return function_exists( 'wp_supports_ai' ) && function_exists( 'wp_get_connectors' ) ? array( 'ai_connectors' => (bool) self::ai_connectors() ) : array();
	}

	/**
	 * The AI providers that WordPress may use and that have credentials, by name. Empty when the
	 * AI support of WordPress is off: the core then registers no AI providers at all.
	 *
	 * @return string[]
	 */
	public static function ai_connectors() {
		if ( ! function_exists( 'wp_supports_ai' ) || ! function_exists( 'wp_get_connectors' ) || ! wp_supports_ai() ) {
			return array();
		}
		$names = array();
		foreach ( wp_get_connectors() as $id => $connector ) {
			if ( ! is_array( $connector ) || 'ai_provider' !== ( isset( $connector['type'] ) ? $connector['type'] : '' ) ) {
				continue;
			}
			$auth = isset( $connector['authentication'] ) && is_array( $connector['authentication'] ) ? $connector['authentication'] : array();
			if ( self::has_credentials( $auth ) ) {
				$names[] = isset( $connector['name'] ) && is_string( $connector['name'] ) ? $connector['name'] : (string) $id;
			}
		}
		return $names;
	}

	/**
	 * Whether the credentials of a connector are set: from the environment, a constant or the database.
	 *
	 * @param array $auth Authentication of the connector.
	 * @return bool
	 */
	private static function has_credentials( array $auth ) {
		$method = isset( $auth['method'] ) ? $auth['method'] : '';
		if ( 'none' === $method ) {
			return true;
		}
		foreach ( array( 'env_var_name', 'constant_name' ) as $field ) {
			$name = isset( $auth[ $field ] ) && is_string( $auth[ $field ] ) ? $auth[ $field ] : '';
			if ( '' === $name ) {
				continue;
			}
			if ( 'env_var_name' === $field && '' !== (string) getenv( $name ) ) {
				return true;
			}
			if ( 'constant_name' === $field && defined( $name ) && '' !== (string) constant( $name ) ) {
				return true;
			}
		}
		$setting = isset( $auth['setting_name'] ) && is_string( $auth['setting_name'] ) ? $auth['setting_name'] : '';
		return '' !== $setting && ! empty( get_option( $setting, '' ) );
	}

	/**
	 * Transient with the last answer about the listing of the uploads.
	 */
	const LISTING = 'lhc_dir_listing';

	/**
	 * Whether the debug log lies as a file in the web directory, where the web server usually
	 * hands it to anyone who asks for its address.
	 *
	 * @return bool
	 */
	private static function debug_log_public() {
		// A log left behind after debugging was switched off is just as readable.
		$files = array( WP_CONTENT_DIR . '/debug.log' );
		if ( defined( 'WP_DEBUG_LOG' ) && is_string( WP_DEBUG_LOG ) && ! in_array( strtolower( WP_DEBUG_LOG ), array( '', '1', 'true' ), true ) ) {
			$files[] = WP_DEBUG_LOG;
		}
		// Both directories are served by the web server, even when wp-content lies elsewhere.
		$roots = array_filter( array( realpath( ABSPATH ), realpath( WP_CONTENT_DIR ) ) );
		foreach ( $files as $file ) {
			$real = realpath( $file );
			if ( ! $real || ! is_file( $real ) || filesize( $real ) <= 0 ) {
				continue;
			}
			foreach ( $roots as $root ) {
				if ( 0 === strpos( $real, trailingslashit( $root ) ) ) {
					return true;
				}
			}
		}
		return false;
	}

	/**
	 * Whether the web server lists the files of the uploads directory. Asked once in six hours
	 * by the site itself; that request is the one a visitor would send for the folder address.
	 *
	 * @return bool
	 */
	private static function dir_listing() {
		$uploads = wp_upload_dir( null, false );
		if ( empty( $uploads['basedir'] ) || empty( $uploads['baseurl'] ) ) {
			return false;
		}
		foreach ( array( 'index.php', 'index.html', 'index.htm' ) as $index ) {
			if ( file_exists( trailingslashit( $uploads['basedir'] ) . $index ) ) {
				return false;
			}
		}
		$cached = get_transient( self::LISTING );
		if ( false !== $cached ) {
			return 'yes' === $cached;
		}
		$response = wp_remote_get(
			trailingslashit( $uploads['baseurl'] ),
			array(
				'timeout'             => 5,
				'redirection'         => 0,
				'limit_response_size' => 16384,
				/** This filter is documented in wp-includes/class-wp-http-streams.php */
				'sslverify'           => (bool) apply_filters( 'https_local_ssl_verify', false ),
				'user-agent'          => 'Lighthouse Connector/' . LHC_VERSION . ' (self check)',
			)
		);
		$body     = is_wp_error( $response ) ? '' : (string) wp_remote_retrieve_body( $response );
		$listed   = 200 === (int) wp_remote_retrieve_response_code( $response ) && ( false !== strpos( $body, '<title>Index of' ) || false !== strpos( $body, '<h1>Index of' ) );
		set_transient( self::LISTING, $listed ? 'yes' : 'no', 6 * HOUR_IN_SECONDS );
		return $listed;
	}

	/**
	 * Whether PHP itself is set to show errors in the browser. WordPress switches the output
	 * off for its own interfaces, so only the value of the PHP configuration tells.
	 *
	 * @return bool
	 */
	private static function php_display_errors() {
		if ( ! function_exists( 'ini_get_all' ) ) {
			return false;
		}
		$all = @ini_get_all( null, true ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may be restricted by the host.
		if ( ! is_array( $all ) || ! isset( $all['display_errors']['global_value'] ) ) {
			return false;
		}
		return in_array( strtolower( (string) $all['display_errors']['global_value'] ), array( '1', 'on', 'true', 'yes', 'stdout' ), true );
	}

	/**
	 * Files in the web directory that give away access data or source code when the web
	 * server hands them out: database dumps, version control, diagnostic scripts. Names only.
	 *
	 * @return string[]
	 */
	public static function exposed_files() {
		$found = array();
		foreach ( array( '.git', '.svn', '.env', 'phpinfo.php', 'info.php', 'adminer.php' ) as $name ) {
			if ( file_exists( ABSPATH . $name ) ) {
				$found[] = $name;
			}
		}
		foreach ( array( '*.sql', '*.sql.gz', '*.sql.zip', '*.sql.bz2' ) as $pattern ) {
			foreach ( (array) glob( ABSPATH . $pattern ) as $file ) {
				$found[] = basename( $file );
			}
		}
		return array_slice( array_values( array_unique( $found ) ), 0, 10 );
	}

	/**
	 * Whether a copy of wp-config.php lies in the web directory, left behind by an editor or an administrator.
	 *
	 * @return bool
	 */
	private static function config_backup() {
		foreach ( array( 'wp-config.php.bak', 'wp-config.php~', 'wp-config.php.old', 'wp-config.php.save', 'wp-config.php.orig', 'wp-config.bak', 'wp-config.txt' ) as $name ) {
			if ( file_exists( ABSPATH . $name ) ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Further facts that are not yes/no values.
	 *
	 * @return array
	 */
	public static function info() {
		$admins  = get_users(
			array(
				'role'    => 'administrator',
				'fields'  => 'ID',
				'exclude' => LHC_Tech_User::ids(),
			)
		);
		$uploads = wp_upload_dir( null, false );
		return array(
			'default_role'  => (string) get_option( 'default_role', 'subscriber' ),
			'admin_count'   => count( $admins ),
			'content_url'   => content_url(),
			'exposed_files' => self::exposed_files(),
			'uploads_url'   => isset( $uploads['baseurl'] ) ? (string) $uploads['baseurl'] : '',
			'ai_connectors' => self::ai_connectors(),
			'dropins'       => self::dropins(),
			'stale'         => self::stale_accounts(),
		);
	}

	/**
	 * Whether every user of the server may write the configuration file.
	 *
	 * @return bool
	 */
	private static function config_writable() {
		$path = file_exists( ABSPATH . 'wp-config.php' ) ? ABSPATH . 'wp-config.php' : dirname( ABSPATH ) . '/wp-config.php';
		if ( 'WIN' === strtoupper( substr( PHP_OS, 0, 3 ) ) || ! file_exists( $path ) ) {
			return false;
		}
		$perms = @fileperms( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may be forbidden by open_basedir.
		return false !== $perms && 0 !== ( $perms & 0002 );
	}

	/**
	 * Whether WordPress may not install its own security releases.
	 *
	 * @return bool
	 */
	private static function auto_updates_off() {
		if ( defined( 'AUTOMATIC_UPDATER_DISABLED' ) && AUTOMATIC_UPDATER_DISABLED ) {
			return true;
		}
		if ( defined( 'WP_AUTO_UPDATE_CORE' ) && in_array( WP_AUTO_UPDATE_CORE, array( false, 'false', 0, '0' ), true ) ) {
			return true;
		}
		return defined( 'DISALLOW_FILE_MODS' ) && DISALLOW_FILE_MODS;
	}

	/**
	 * Result of the last file check, if there is one.
	 *
	 * @return array|null
	 */
	public static function last_scan() {
		$scan = get_option( self::OPTION, null );
		return is_array( $scan ) && isset( $scan['at'] ) ? $scan : null;
	}

	/**
	 * Runs the file check when the last one is older than a day.
	 */
	public static function scan_if_due() {
		$scan = self::last_scan();
		if ( ! $scan || ( time() - (int) $scan['at'] ) >= self::MAX_AGE || get_bloginfo( 'version' ) !== ( isset( $scan['version'] ) ? $scan['version'] : '' ) ) {
			self::scan();
		}
	}

	/**
	 * Checks the files and remembers the result.
	 *
	 * @return array
	 */
	public static function scan() {
		$started      = microtime( true );
		$result       = array_merge(
			array(
				'at'      => time(),
				'version' => get_bloginfo( 'version' ),
			),
			self::check_core( $started ),
			self::check_uploads( $started )
		);
		$result['ms'] = (int) round( ( microtime( true ) - $started ) * 1000 );
		if ( false === get_option( self::OPTION, false ) ) {
			add_option( self::OPTION, $result, '', false );
		} else {
			update_option( self::OPTION, $result, false );
		}
		return $result;
	}

	/**
	 * Official checksums of this WordPress version, one set per language edition that may be
	 * installed here. A site in another language runs either the translated edition, whose
	 * files differ slightly, or the English one with a language pack, or a mix of both right
	 * after an update. A file is genuine when one of the editions knows it.
	 *
	 * @param string $version WordPress version.
	 * @return array<string,array> Edition => file => checksum.
	 */
	private static function core_checksums( $version ) {
		$editions = array();
		if ( ! empty( $GLOBALS['wp_local_package'] ) && is_string( $GLOBALS['wp_local_package'] ) ) {
			$editions[] = $GLOBALS['wp_local_package'];
		}
		$editions[] = get_locale();
		$editions[] = 'en_US';
		$sets       = array();
		foreach ( array_unique( $editions ) as $edition ) {
			$checksums = get_core_checksums( $version, $edition );
			if ( is_array( $checksums ) && $checksums ) {
				$sets[ $edition ] = $checksums;
			}
		}
		return $sets;
	}

	/**
	 * Compares the files of WordPress with the official checksums and looks for program
	 * files that do not belong to WordPress.
	 *
	 * @param float $started Start of the check.
	 * @return array
	 */
	private static function check_core( $started ) {
		require_once ABSPATH . 'wp-admin/includes/update.php';
		$version = get_bloginfo( 'version' );
		$sets    = self::core_checksums( $version );
		if ( ! $sets ) {
			return array( 'core_checked' => false );
		}
		$known = array();
		foreach ( $sets as $checksums ) {
			foreach ( $checksums as $file => $sum ) {
				foreach ( is_array( $sum ) ? $sum : array( $sum ) as $one ) {
					$known[ $file ][ $one ] = true;
				}
			}
		}
		// Files that are often removed or adapted on purpose.
		$relaxed  = array( 'readme.html', 'license.txt', 'liesmich.html', 'wp-config-sample.php' );
		$modified = array();
		$missing  = 0;
		// The files of the first edition are the ones expected here.
		foreach ( array_keys( reset( $sets ) ) as $file ) {
			if ( 0 === strpos( $file, 'wp-content/' ) || in_array( $file, $relaxed, true ) ) {
				continue;
			}
			$path = ABSPATH . $file;
			if ( ! file_exists( $path ) ) {
				++$missing;
				continue;
			}
			if ( ! isset( $known[ $file ][ md5_file( $path ) ] ) ) {
				$modified[] = $file;
			}
			if ( ( microtime( true ) - $started ) > self::MAX_TIME ) {
				return array( 'core_checked' => false );
			}
		}

		// Program files inside the WordPress folders that no release contains.
		$unknown = array();
		foreach ( array( 'wp-admin', 'wp-includes' ) as $dir ) {
			foreach ( self::program_files( ABSPATH . $dir, $started ) as $path ) {
				$file = str_replace( '\\', '/', substr( $path, strlen( ABSPATH ) ) );
				if ( ! isset( $known[ $file ] ) ) {
					$unknown[] = $file;
				}
			}
		}
		foreach ( (array) glob( ABSPATH . '*.php' ) as $path ) {
			$file = wp_basename( $path );
			// The template of the official WordPress Docker image counts as known only unchanged.
			if ( 'wp-config-docker.php' === $file && in_array( md5_file( $path ), self::DOCKER_CONFIG, true ) ) {
				continue;
			}
			if ( 'wp-config.php' !== $file && ! isset( $known[ $file ] ) ) {
				$unknown[] = $file;
			}
		}
		sort( $modified );
		sort( $unknown );
		return array(
			'core_checked'   => true,
			'core_editions'  => array_keys( $sets ),
			'modified'       => array_slice( $modified, 0, self::LIST_SIZE ),
			'modified_count' => count( $modified ),
			'missing_count'  => $missing,
			'unknown'        => array_slice( $unknown, 0, self::LIST_SIZE ),
			'unknown_count'  => count( $unknown ),
		);
	}

	/**
	 * Whether a PHP file contains no program: nothing but comments, or only the usual line that
	 * ends a direct call. Plugins put such files into their folders against directory listings.
	 *
	 * @param string $path Absolute path.
	 * @return bool
	 */
	public static function is_placeholder( $path ) {
		$size = @filesize( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- unreadable files count as programs.
		// Data files can be large; a file with a program in it is told apart by its content.
		if ( false === $size || $size > 2097152 ) {
			return false;
		}
		$code = @file_get_contents( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		if ( false === $code ) {
			return false;
		}
		if ( function_exists( 'token_get_all' ) ) {
			$rest = '';
			foreach ( token_get_all( $code ) as $token ) {
				if ( ! is_array( $token ) ) {
					$rest .= $token;
				} elseif ( T_INLINE_HTML === $token[0] ) {
					$rest .= trim( $token[1] );
				} elseif ( ! in_array( $token[0], array( T_OPEN_TAG, T_CLOSE_TAG, T_COMMENT, T_DOC_COMMENT, T_WHITESPACE ), true ) ) {
					$rest .= $token[1];
				}
			}
		} else {
			$rest = preg_replace( array( '#/\*.*?\*/#s', '%^\s*(//|\#)[^\n]*%m', '/<\?php|\?>/i' ), '', $code );
		}
		$rest = strtolower( str_replace( '"', "'", preg_replace( '/\s+/', '', (string) $rest ) ) );
		$stop = '(exit|die)(\\(\\))?;';
		// Answers with a fixed status and nothing else, as some plugins write into their folders ("404 Not Found").
		$deny = "header\\((\\\$_server\\['server_protocol'\\]\\.)?'(status:)?(http\\/[0-9.]+)?[0-9]{3}[a-z]*'(,(true|false))?(,[0-9]{3})?\\);|http_response_code\\([0-9]{3}\\);";
		if ( preg_match( "/^({$stop}|{$deny}|if\\(!defined\\('[a-z0-9_]+'\\)\\)\\{?{$stop}\\}?|defined\\('[a-z0-9_]+'\\)(\\|\\||or){$stop})*$/", $rest ) ) {
			return true;
		}
		return function_exists( 'token_get_all' ) && self::is_data( $code );
	}

	/**
	 * Whether a PHP file only hands back data: a return of fixed values (strings, numbers, true,
	 * false, null, arrays of these), as plugins write their caches and settings. Such a file runs
	 * no program, neither included nor called directly.
	 *
	 * @param string $code File content.
	 * @return bool
	 */
	public static function is_data( $code ) {
		$plain    = array( T_OPEN_TAG, T_CLOSE_TAG, T_WHITESPACE, T_COMMENT, T_DOC_COMMENT, T_RETURN, T_ARRAY, T_CONSTANT_ENCAPSED_STRING, T_LNUMBER, T_DNUMBER, T_DOUBLE_ARROW, T_IF, T_EXIT, T_BOOLEAN_OR, T_LOGICAL_OR );
		$returned = false;
		$prev     = array( '', '' ); // the two significant tokens before, to see what exit is given
		foreach ( token_get_all( $code ) as $token ) {
			$kind = is_array( $token ) ? $token[0] : $token;
			if ( ! in_array( $kind, array( T_WHITESPACE, T_COMMENT, T_DOC_COMMENT ), true ) ) {
				// exit prints what it is given; only an exit without a value is no output.
				if ( T_EXIT === $prev[1] && '(' !== $kind && ';' !== $kind || T_EXIT === $prev[0] && '(' === $prev[1] && ')' !== $kind ) {
					return false;
				}
				$prev = array( $prev[1], $kind );
			}
			if ( ! is_array( $token ) ) {
				if ( false === strpos( '[](),;-+!{}', $token ) ) {
					return false;
				}
				continue;
			}
			if ( T_INLINE_HTML === $token[0] ) {
				if ( '' !== trim( $token[1] ) ) {
					return false;
				}
				continue;
			}
			if ( T_STRING === $token[0] ) {
				// The constants of the language and the usual guard against direct calls.
				if ( ! in_array( strtolower( $token[1] ), array( 'true', 'false', 'null', 'defined' ), true ) ) {
					return false;
				}
				continue;
			}
			if ( defined( 'T_NAME_FULLY_QUALIFIED' ) && T_NAME_FULLY_QUALIFIED === $token[0] && in_array( strtolower( $token[1] ), array( '\\true', '\\false', '\\null', '\\defined' ), true ) ) {
				continue;
			}
			if ( ! in_array( $token[0], $plain, true ) ) {
				return false;
			}
			if ( T_RETURN === $token[0] ) {
				$returned = true;
			}
		}
		return $returned;
	}

	/**
	 * Looks for program files in the upload folder, where only media belong. Each file is judged
	 * by evidence: what its content does (signals), which installed plugin or theme it belongs to
	 * (the folder it lies in), and whether the web server runs PHP there at all.
	 *
	 * @param float $started Start of the check.
	 * @return array
	 */
	private static function check_uploads( $started ) {
		$uploads = wp_upload_dir( null, false );
		$base    = isset( $uploads['basedir'] ) ? (string) $uploads['basedir'] : '';
		if ( '' === $base || ! is_dir( $base ) ) {
			return array(
				'uploads_checked'   => true,
				'uploads_php'       => array(),
				'uploads_php_count' => 0,
			);
		}
		$complete = true;
		$found    = array();
		foreach ( self::program_files( $base, $started, $complete ) as $path ) {
			if ( self::is_placeholder( $path ) ) {
				continue;
			}
			$found[ str_replace( '\\', '/', ltrim( substr( $path, strlen( $base ) ), '/\\' ) ) ] = $path;
		}
		$owners = self::owners();
		$files  = array();
		$counts = array(
			'suspicious' => 0,
			'unknown'    => 0,
			'plugin'     => 0,
		);
		foreach ( $found as $name => $path ) {
			$signals = self::signals( $path );
			$owner   = self::owner_of( $name, $owners );
			$class   = self::is_suspicious( $signals ) ? 'suspicious' : ( $owner ? 'plugin' : 'unknown' );
			++$counts[ $class ];
			$files[] = array(
				'path'     => $name,
				'size'     => (int) @filesize( $path ), // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may vanish meanwhile.
				'modified' => (int) @filemtime( $path ), // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may vanish meanwhile.
				'class'    => $class,
				'owner'    => $owner,
				'signals'  => $signals,
			);
		}
		// The list shows the files that matter most first: suspicious, unknown, then those of plugins.
		$rank = array(
			'suspicious' => 0,
			'unknown'    => 1,
			'plugin'     => 2,
		);
		usort(
			$files,
			function ( $a, $b ) use ( $rank ) {
				return $rank[ $a['class'] ] - $rank[ $b['class'] ] ?: strcmp( $a['path'], $b['path'] );
			}
		);
		$listed = array_slice( $files, 0, self::LIST_SIZE * 2 );
		return array(
			'uploads_checked'    => $complete,
			'uploads_php'        => array_map(
				function ( $f ) {
					return $f['path'];
				},
				array_slice( $files, 0, self::LIST_SIZE )
			),
			'uploads_php_files'  => $listed,
			'uploads_php_count'  => count( $found ),
			'uploads_php_counts' => $counts,
			'uploads_exec'       => $found || $complete ? self::php_runs_in( $base, isset( $uploads['baseurl'] ) ? (string) $uploads['baseurl'] : '' ) : 'unknown',
		);
	}

	/**
	 * The installed plugins and themes by the folder they live in.
	 *
	 * @return array folder => name
	 */
	private static function owners() {
		if ( ! function_exists( 'get_plugins' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		$out = array();
		foreach ( get_plugins() as $file => $data ) {
			$dir = dirname( $file );
			if ( '.' !== $dir && '' !== $dir ) {
				$out[ strtolower( $dir ) ] = isset( $data['Name'] ) && '' !== $data['Name'] ? (string) $data['Name'] : $dir;
			}
		}
		foreach ( wp_get_themes() as $slug => $theme ) {
			$out[ strtolower( (string) $slug ) ] = (string) $theme->get( 'Name' );
		}
		return $out;
	}

	/**
	 * The plugin or theme a file in the upload folder belongs to: the one whose folder name the
	 * first folder of the path is, or starts with it ("forms" for "forms-lite").
	 *
	 * @param string $name   Path below the upload folder.
	 * @param array  $owners folder => name.
	 * @return string Name, or '' when it belongs to none.
	 */
	private static function owner_of( $name, array $owners ) {
		$parts = explode( '/', strtolower( $name ) );
		if ( count( $parts ) < 2 ) {
			return '';
		}
		$top = $parts[0];
		// Year folders hold the media; a file there never belongs to a plugin.
		if ( preg_match( '/^\d{4}$/', $top ) || strlen( $top ) < 3 ) {
			return '';
		}
		if ( isset( $owners[ $top ] ) ) {
			return $owners[ $top ];
		}
		foreach ( $owners as $dir => $label ) {
			if ( 0 === strpos( $dir, $top . '-' ) || 0 === strpos( $top, $dir . '-' ) ) {
				return $label;
			}
		}
		return '';
	}

	/**
	 * What in a PHP file looks like attack code: running code or commands, reading the request,
	 * hiding code, writing files. A file with none of these is not harmless by itself, but it is
	 * not a typical web shell either.
	 *
	 * @param string $path Absolute path.
	 * @return string[] Signal codes.
	 */
	public static function signals( $path ) {
		$size = @filesize( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- unreadable files count as suspicious.
		if ( false === $size ) {
			return array( 'unreadable' );
		}
		if ( $size > 2097152 ) {
			return array( 'large' );
		}
		$code = @file_get_contents( $path ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		if ( false === $code ) {
			return array( 'unreadable' );
		}
		return self::signals_in( $code );
	}

	/**
	 * The signals of a piece of PHP code; see signals().
	 *
	 * @param string $code PHP code.
	 * @return string[]
	 */
	public static function signals_in( $code ) {
		$found = array();
		$run   = array( 'eval', 'assert', 'create_function', 'system', 'exec', 'shell_exec', 'passthru', 'popen', 'proc_open', 'pcntl_exec' );
		$hide  = array( 'base64_decode', 'gzinflate', 'gzuncompress', 'gzdecode', 'str_rot13', 'convert_uudecode' );
		$write = array( 'file_put_contents', 'fwrite', 'fputs', 'move_uploaded_file', 'copy', 'rename', 'unlink', 'chmod', 'mail', 'curl_exec', 'fsockopen', 'stream_socket_client', 'file_get_contents', 'fopen', 'include', 'require' );
		$hit   = function ( $code ) use ( &$found ) {
			$found[ $code ] = true;
		};
		if ( ! function_exists( 'token_get_all' ) ) {
			// Without the tokenizer a plain search has to do.
			$lower = strtolower( $code );
			foreach ( array(
				'eval('          => 'run',
				'base64_decode(' => 'hide',
				'gzinflate('     => 'hide',
				'$_get'          => 'request',
				'$_post'         => 'request',
				'$_request'      => 'request',
				'$_cookie'       => 'request',
				'$_files'        => 'request',
				'shell_exec('    => 'run',
				'system('        => 'run',
				'passthru('      => 'run',
			) as $needle => $signal ) {
				if ( false !== strpos( $lower, $needle ) ) {
					$hit( $signal );
				}
			}
			return array_keys( $found );
		}
		$tokens = token_get_all( $code );
		$count  = count( $tokens );
		for ( $i = 0; $i < $count; $i++ ) {
			$t = $tokens[ $i ];
			if ( ! is_array( $t ) ) {
				if ( '`' === $t ) {
					$hit( 'run' );
				}
				continue;
			}
			switch ( $t[0] ) {
				case T_EVAL:
					$hit( 'run' );
					break;
				case T_INCLUDE:
				case T_INCLUDE_ONCE:
				case T_REQUIRE:
				case T_REQUIRE_ONCE:
					$hit( 'load' );
					break;
				case T_VARIABLE:
					if ( preg_match( '/^\$(_GET|_POST|_REQUEST|_COOKIE|_FILES)$/i', $t[1] ) ) {
						$hit( 'request' );
					}
					// A call through a variable: $f( ... ).
					$next = self::next_token( $tokens, $i );
					if ( '(' === $next ) {
						$hit( 'dynamic' );
					}
					break;
				case T_STRING:
					$name = strtolower( $t[1] );
					if ( '(' !== self::next_token( $tokens, $i ) ) {
						break;
					}
					if ( in_array( $name, $run, true ) ) {
						$hit( 'run' );
					} elseif ( in_array( $name, $hide, true ) ) {
						$hit( 'hide' );
					} elseif ( in_array( $name, $write, true ) ) {
						$hit( 'files' );
					} elseif ( 'preg_replace' === $name && preg_match( '/\/[a-z]*e[a-z]*[\'"]\s*,/i', substr( $code, 0, 200000 ) ) ) {
						$hit( 'run' );
					}
					break;
				case T_CONSTANT_ENCAPSED_STRING:
				case T_ENCAPSED_AND_WHITESPACE:
					// Long runs of encoded text are how code is hidden.
					if ( strlen( $t[1] ) > 400 && preg_match( '/[A-Za-z0-9+\/=]{400,}|(\\x[0-9a-f]{2}){40,}/i', $t[1] ) ) {
						$hit( 'hide' );
					}
					break;
			}
		}
		return array_keys( $found );
	}

	/**
	 * Whether the signals of a file are the evidence of attack code: running code or commands,
	 * hidden code, or reading the request together with writing, loading or calling through a
	 * variable. Each of the weaker signals alone occurs in ordinary plugin code too.
	 *
	 * @param string[] $signals Signal codes.
	 * @return bool
	 */
	public static function is_suspicious( array $signals ) {
		$has = array_flip( $signals );
		if ( isset( $has['run'] ) || isset( $has['hide'] ) || isset( $has['large'] ) || isset( $has['unreadable'] ) ) {
			return true;
		}
		return isset( $has['request'] ) && ( isset( $has['files'] ) || isset( $has['load'] ) || isset( $has['dynamic'] ) );
	}

	/**
	 * The next token after $i that is not white space or a comment.
	 *
	 * @param array $tokens Tokens.
	 * @param int   $i      Position.
	 * @return string|int Character, or token type.
	 */
	private static function next_token( array $tokens, $i ) {
		$count = count( $tokens );
		for ( $j = $i + 1; $j < $count; $j++ ) {
			$t = $tokens[ $j ];
			if ( is_array( $t ) && in_array( $t[0], array( T_WHITESPACE, T_COMMENT, T_DOC_COMMENT ), true ) ) {
				continue;
			}
			return is_array( $t ) ? $t[0] : $t;
		}
		return '';
	}

	/**
	 * Whether the web server runs PHP in the upload folder: a harmless test file is put there for
	 * a moment and fetched through the address of the site. The answer is "yes", "no" or
	 * "unknown" (the folder is not writable or the site cannot reach itself).
	 *
	 * @param string $dir Upload folder.
	 * @param string $url Its address.
	 * @return string
	 */
	public static function php_runs_in( $dir, $url ) {
		if ( '' === $url || ! is_writable( $dir ) ) {
			return 'unknown';
		}
		LHC_Temp::drop_old( $dir, 'lhc-test-*.php' );
		$token = wp_generate_password( 20, false, false );
		$file  = trailingslashit( $dir ) . 'lhc-test-' . strtolower( wp_generate_password( 12, false, false ) ) . '.php';
		LHC_Temp::drop_at_end( $file );
		// Run, the file answers with the joined text; delivered as text, the source contains it only in parts.
		if ( false === @file_put_contents( $file, "<?php\necho 'lhc-' . 'probe-' . '" . $token . "';\n" ) ) { // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- short-lived test file.
			return 'unknown';
		}
		try {
			$response = wp_remote_get(
				trailingslashit( $url ) . basename( $file ),
				array(
					'timeout'     => 10,
					'redirection' => 0,
					'sslverify'   => false,
					'headers'     => array( 'Cache-Control' => 'no-cache' ),
				)
			);
		} finally {
			@unlink( $file ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged, WordPress.WP.AlternativeFunctions.unlink_unlink -- the test file goes at once.
		}
		if ( is_wp_error( $response ) ) {
			return 'unknown';
		}
		$body = (string) wp_remote_retrieve_body( $response );
		if ( false !== strpos( $body, 'lhc-probe-' . $token ) ) {
			return 'yes';
		}
		$code = (int) wp_remote_retrieve_response_code( $response );
		// Refused, missing or delivered as plain text: not run. A failing server says nothing.
		return $code >= 500 || 0 === $code ? 'unknown' : 'no';
	}

	/**
	 * Lists the program files below a folder.
	 *
	 * @param string $dir      Folder.
	 * @param float  $started  Start of the check.
	 * @param bool   $complete Set to false when the limits stopped the walk.
	 * @return string[] Absolute paths.
	 */
	private static function program_files( $dir, $started, &$complete = true ) {
		$files = array();
		if ( ! is_dir( $dir ) ) {
			return $files;
		}
		$count = 0;
		try {
			$walker = new RecursiveIteratorIterator( new RecursiveDirectoryIterator( $dir, FilesystemIterator::SKIP_DOTS ), RecursiveIteratorIterator::LEAVES_ONLY, RecursiveIteratorIterator::CATCH_GET_CHILD );
			foreach ( $walker as $file ) {
				if ( ++$count > self::MAX_FILES || ( 0 === $count % 500 && ( microtime( true ) - $started ) > self::MAX_TIME ) ) {
					$complete = false;
					break;
				}
				if ( $file->isFile() && preg_match( '/\.(php\d?|phtml|phar|pht)$/i', $file->getFilename() ) ) {
					$files[] = $file->getPathname();
				}
			}
		} catch ( Exception $e ) {
			$complete = false;
		}
		return $files;
	}
}
