<?php
/**
 * Protective switches.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Switches that close typical attack surfaces of a site. Each one is off until somebody
 * turns it on, here on the site or from Lighthouse, and each one can be turned off again.
 * They work independently of the pairing; the emergency constant of the connector turns
 * them off together with everything else.
 */
class LHC_Harden {

	const OPTION = 'lhc_harden';

	/**
	 * The names of the switches; switches() adds labels and notes.
	 */
	const KEYS = array( 'file_editor', 'xmlrpc', 'rest_users', 'author_pages', 'app_passwords', 'uploads_php', 'ai', 'pingbacks' );

	/**
	 * The switches with their labels and notes.
	 *
	 * @return array<string,array{label:string,help:string}>
	 */
	public static function switches() {
		return array(
			'file_editor'   => array(
				'label' => __( 'Lock the file editor in the backend', 'lighthouse-connector' ),
				'help'  => __( 'Plugins and themes can no longer be edited in the backend.', 'lighthouse-connector' ),
			),
			'xmlrpc'        => array(
				'label' => __( 'Switch off XML-RPC', 'lighthouse-connector' ),
				'help'  => __( 'Do not switch on if the WordPress app or another service uses it.', 'lighthouse-connector' ),
			),
			'rest_users'    => array(
				'label' => __( 'User list of the REST API only for signed-in users', 'lighthouse-connector' ),
				'help'  => __( 'Visitors no longer read user names at /wp-json/wp/v2/users. Author names on posts stay visible.', 'lighthouse-connector' ),
			),
			'author_pages'  => array(
				'label' => __( 'Do not reveal user names through ?author=', 'lighthouse-connector' ),
				'help'  => __( 'Author pages stay reachable at their address.', 'lighthouse-connector' ),
			),
			'app_passwords' => array(
				'label' => __( 'Switch off application passwords', 'lighthouse-connector' ),
				'help'  => __( 'Do not switch on if apps or services sign in with application passwords.', 'lighthouse-connector' ),
			),
			'uploads_php'   => array(
				'label' => __( 'Block PHP in the uploads folder', 'lighthouse-connector' ),
				'help'  => __( 'Places a blocking .htaccess there. Works with Apache and LiteSpeed; with Nginx the rule belongs in the server configuration.', 'lighthouse-connector' ),
			),
			'ai'            => array(
				'label' => __( 'Switch off the AI functions of WordPress', 'lighthouse-connector' ),
				'help'  => __( 'From WordPress 7.0: no AI providers and no AI requests. Stored API keys stay.', 'lighthouse-connector' ),
			),
			'pingbacks'     => array(
				'label' => __( 'Switch off pingbacks and trackbacks', 'lighthouse-connector' ),
				'help'  => __( 'Posts no longer take notifications of links from other sites and send none. Stored comments stay.', 'lighthouse-connector' ),
			),
		);
	}

	/**
	 * The rules that stop the web server from running PHP in the upload folder.
	 *
	 * @return string[]
	 */
	private static function uploads_rules() {
		return array(
			'<FilesMatch "\.(php[0-9]?|phtml|phar|pht)$">',
			'	<IfModule mod_authz_core.c>',
			'		Require all denied',
			'	</IfModule>',
			'	<IfModule !mod_authz_core.c>',
			'		Order allow,deny',
			'		Deny from all',
			'	</IfModule>',
			'</FilesMatch>',
		);
	}

	/**
	 * Writes or removes the rules in the .htaccess of the upload folder, between the markers of
	 * Lighthouse; whatever else the file holds stays.
	 *
	 * @param bool $on Whether the rules belong there.
	 * @return bool Whether the file says what it should.
	 */
	public static function sync_uploads( $on ) {
		$uploads = wp_upload_dir( null, false );
		$dir     = isset( $uploads['basedir'] ) ? (string) $uploads['basedir'] : '';
		if ( '' === $dir || ! is_dir( $dir ) ) {
			return false;
		}
		$file = trailingslashit( $dir ) . '.htaccess';
		if ( ! $on && ! file_exists( $file ) ) {
			return true;
		}
		if ( ! function_exists( 'insert_with_markers' ) ) {
			require_once ABSPATH . 'wp-admin/includes/misc.php';
		}
		return (bool) insert_with_markers( $file, 'Lighthouse', $on ? self::uploads_rules() : array() );
	}

	/**
	 * Switches that are turned on.
	 *
	 * @return string[]
	 */
	public static function enabled() {
		$stored = get_option( self::OPTION, array() );
		return is_array( $stored ) ? array_values( array_intersect( self::KEYS, $stored ) ) : array();
	}

	/**
	 * Whether a switch is turned on.
	 *
	 * @param string $key Switch.
	 * @return bool
	 */
	public static function is_on( $key ) {
		return in_array( $key, self::enabled(), true );
	}

	/**
	 * Turns switches on or off. Switches that are not named keep their state.
	 *
	 * @param array<string,bool> $changes Switch => state.
	 */
	public static function set( array $changes ) {
		$enabled = array_fill_keys( self::enabled(), true );
		foreach ( $changes as $key => $on ) {
			if ( ! in_array( $key, self::KEYS, true ) ) {
				continue;
			}
			if ( $on ) {
				$enabled[ $key ] = true;
			} else {
				unset( $enabled[ $key ] );
			}
		}
		$was = self::is_on( 'uploads_php' );
		update_option( self::OPTION, array_keys( $enabled ), true );
		// This switch lives in a file of the web server, not in WordPress.
		if ( array_key_exists( 'uploads_php', $changes ) && (bool) $changes['uploads_php'] !== $was ) {
			self::sync_uploads( (bool) $changes['uploads_php'] );
		}
	}

	/**
	 * Applies the switches that are turned on.
	 */
	public static function init() {
		$on = self::enabled();
		if ( in_array( 'file_editor', $on, true ) ) {
			add_filter( 'map_meta_cap', array( __CLASS__, 'deny_file_editor' ), 10, 2 );
		}
		if ( in_array( 'xmlrpc', $on, true ) ) {
			if ( defined( 'XMLRPC_REQUEST' ) && XMLRPC_REQUEST ) {
				status_header( 403 );
				header( 'Content-Type: text/plain; charset=utf-8' );
				echo esc_html__( 'XML-RPC is switched off on this site.', 'lighthouse-connector' );
				exit;
			}
			add_filter( 'xmlrpc_enabled', '__return_false' );
			add_filter( 'xmlrpc_methods', '__return_empty_array' );
			add_filter( 'wp_headers', array( __CLASS__, 'drop_pingback_header' ) );
		}
		if ( in_array( 'rest_users', $on, true ) ) {
			add_filter( 'rest_pre_dispatch', array( __CLASS__, 'guard_rest_users' ), 10, 3 );
		}
		if ( in_array( 'author_pages', $on, true ) ) {
			add_action( 'template_redirect', array( __CLASS__, 'guard_author_query' ), 1 );
		}
		if ( in_array( 'app_passwords', $on, true ) ) {
			add_filter( 'wp_is_application_passwords_available', '__return_false' );
		}
		if ( in_array( 'pingbacks', $on, true ) ) {
			add_filter( 'pings_open', '__return_false', PHP_INT_MAX );
			add_filter( 'xmlrpc_methods', array( __CLASS__, 'drop_pingback_methods' ) );
			add_filter( 'wp_headers', array( __CLASS__, 'drop_pingback_header' ) );
			add_action( 'pre_ping', array( __CLASS__, 'drop_pings' ) );
		}
		if ( in_array( 'ai', $on, true ) ) {
			// Last in line, so that no other code can turn the AI support of WordPress on again.
			add_filter( 'wp_supports_ai', '__return_false', PHP_INT_MAX );
		}
	}

	/**
	 * Refuses the editors for plugin and theme files.
	 *
	 * @param string[] $caps Required primitive capabilities.
	 * @param string   $cap  Requested capability.
	 * @return string[]
	 */
	public static function deny_file_editor( $caps, $cap ) {
		return in_array( $cap, array( 'edit_plugins', 'edit_themes', 'edit_files' ), true ) ? array( 'do_not_allow' ) : $caps;
	}

	/**
	 * Stops advertising the pingback address.
	 *
	 * @param array $headers Headers.
	 * @return array
	 */
	public static function drop_pingback_header( $headers ) {
		unset( $headers['X-Pingback'] );
		return $headers;
	}

	/**
	 * Takes the pingback methods out of XML-RPC.
	 *
	 * @param array $methods Methods.
	 * @return array
	 */
	public static function drop_pingback_methods( $methods ) {
		unset( $methods['pingback.ping'], $methods['pingback.extensions.getPingbacks'] );
		return $methods;
	}

	/**
	 * Sends no pingbacks to the sites a post links to.
	 *
	 * @param array $links Addresses to notify.
	 */
	public static function drop_pings( &$links ) {
		$links = array();
	}

	/**
	 * Lets only signed-in users read the user routes of the REST API.
	 *
	 * @param mixed           $result  Result so far.
	 * @param WP_REST_Server  $server  Server.
	 * @param WP_REST_Request $request Request.
	 * @return mixed
	 */
	public static function guard_rest_users( $result, $server, $request ) {
		if ( ! is_user_logged_in() && preg_match( '#^/wp/v2/users(/|$)#', (string) $request->get_route() ) ) {
			return new WP_Error( 'rest_forbidden', __( 'Only for signed-in users.', 'lighthouse-connector' ), array( 'status' => 401 ) );
		}
		return $result;
	}

	/**
	 * Sends visitors who ask for ?author=N to the front page instead of the page that
	 * carries the login name in its address.
	 */
	public static function guard_author_query() {
		// phpcs:ignore WordPress.Security.NonceVerification.Recommended -- public query, nothing is changed.
		if ( isset( $_GET['author'] ) && ! is_user_logged_in() && ! is_admin() ) {
			wp_safe_redirect( home_url( '/' ), 302 );
			exit;
		}
	}
}
