<?php
/**
 * REST endpoints of the connector.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Two routes exist: one receives signed commands, the other one exchanges a
 * one-time token or a signed ticket for a backend session. Requests that are not
 * signed by a connected Lighthouse instance get a plain rejection without any detail.
 * Commands fetched in pull mode run through the same checks (see LHC_Pull).
 *
 * The signature decides which connection a command belongs to. From then on the command
 * runs in the context of that connection only: its capabilities, its log, its settings.
 */
class LHC_Rest {

	const ROUTE_NAMESPACE = 'lighthouse/v1';
	const SIGNATURE       = 'X-Lighthouse-Signature';
	const MAX_SKEW        = 120;
	const MAX_LIFETIME    = 600;

	/**
	 * Command currently being executed; used to answer in a signed way if the request dies.
	 *
	 * @var array|null
	 */
	private static $current = null;

	/**
	 * Whether the shutdown hook is registered already.
	 *
	 * @var bool
	 */
	private static $shutdown_registered = false;

	/**
	 * Whether the last processed command went into the queue.
	 *
	 * @var bool
	 */
	private static $queued = false;

	/**
	 * Registers the routes.
	 */
	public static function init() {
		add_action( 'rest_api_init', array( __CLASS__, 'register_routes' ) );
		add_filter( 'rest_pre_serve_request', array( __CLASS__, 'serve_raw' ), 10, 2 );
		add_filter( 'rest_authentication_errors', array( __CLASS__, 'own_routes_open' ), PHP_INT_MAX );
	}

	/**
	 * Plugins that close the REST API to visitors would cut
	 * Lighthouse off. The routes of the connector check the signature of every request
	 * themselves and need no signed-in user, so such a lock does not apply to them; all other
	 * routes stay as locked as before.
	 *
	 * @param WP_Error|null|true $result Result of the authentication so far.
	 * @return WP_Error|null|true
	 */
	public static function own_routes_open( $result ) {
		if ( ! is_wp_error( $result ) || is_user_logged_in() ) {
			return $result;
		}
		$route = isset( $GLOBALS['wp']->query_vars['rest_route'] ) ? (string) $GLOBALS['wp']->query_vars['rest_route'] : '';
		$route = '/' . ltrim( $route, '/' );
		return 0 === strpos( $route, '/' . self::ROUTE_NAMESPACE . '/' ) ? null : $result;
	}

	/**
	 * Route registration.
	 */
	public static function register_routes() {
		register_rest_route(
			self::ROUTE_NAMESPACE,
			'/command',
			array(
				'methods'             => 'POST',
				'callback'            => array( __CLASS__, 'handle_command' ),
				// Authentication is the signature check inside the callback.
				'permission_callback' => '__return_true',
			)
		);
		register_rest_route(
			self::ROUTE_NAMESPACE,
			'/login',
			array(
				'methods'             => 'POST',
				'callback'            => array( __CLASS__, 'handle_login' ),
				// Authentication is the one-time token inside the callback.
				'permission_callback' => '__return_true',
			)
		);
	}

	/**
	 * Sends the exact bytes that were signed instead of letting WordPress re-encode them.
	 *
	 * @param bool             $served Whether the request was served already.
	 * @param WP_HTTP_Response $result Response.
	 * @return bool
	 */
	public static function serve_raw( $served, $result ) {
		$data = $result instanceof WP_HTTP_Response ? $result->get_data() : null;
		if ( is_array( $data ) && isset( $data['__lhc_raw'] ) ) {
			echo $data['__lhc_raw']; // phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- signed JSON.
			return true;
		}
		return $served;
	}

	/**
	 * Plain rejection for everything that is not verifiably from Lighthouse. Requests are not
	 * counted per address: a signature or a one-time token cannot be guessed, and behind a proxy
	 * a lock on the address would shut out Lighthouse itself.
	 *
	 * @param int $status HTTP status.
	 * @return WP_REST_Response
	 */
	private static function reject( $status = 403 ) {
		return new WP_REST_Response( array( 'code' => 'rejected' ), $status );
	}

	/**
	 * Builds a signed answer.
	 *
	 * @param array      $command Verified command envelope.
	 * @param bool       $ok      Whether the command succeeded.
	 * @param string     $code    Error code.
	 * @param string     $error   Error text.
	 * @param array|null $data    Payload.
	 * @return array{0:string,1:string} JSON body and its signature.
	 */
	private static function signed_body( array $command, $ok, $code = '', $error = '', $data = null ) {
		$body = wp_json_encode(
			array(
				'v'     => LHC_PROTOCOL,
				'site'  => (string) LHC_State::value( 'site_id' ),
				'nonce' => isset( $command['nonce'] ) ? (string) $command['nonce'] : '',
				'ok'    => (bool) $ok,
				'code'  => (string) $code,
				'error' => (string) $error,
				'time'  => time(),
				'data'  => $data,
			)
		);
		return array( $body, LHC_Crypto::sign( $body ) );
	}

	/**
	 * Builds a signed answer and ends the tracking of the running command.
	 *
	 * @param array      $command Verified command envelope.
	 * @param bool       $ok      Whether the command succeeded.
	 * @param string     $code    Error code.
	 * @param string     $error   Error text.
	 * @param array|null $data    Payload.
	 * @return array{0:string,1:string} JSON body and its signature.
	 */
	private static function answer( array $command, $ok, $code = '', $error = '', $data = null ) {
		self::$current = null;
		return self::signed_body( $command, $ok, $code, $error, $data );
	}

	/**
	 * Receives a signed command.
	 *
	 * @param WP_REST_Request $request Request.
	 * @return WP_REST_Response
	 */
	public static function handle_command( WP_REST_Request $request ) {
		if ( ! LHC_State::any_paired() ) {
			return self::reject();
		}
		self::$queued = false;
		$signed       = self::process( $request->get_body(), (string) $request->get_header( 'x_lighthouse_signature' ), false );
		if ( null === $signed ) {
			return self::reject();
		}
		if ( self::$queued ) {
			// The command waits in the queue of the site; Lighthouse gets the confirmation now
			// and the result when the work is done.
			LHC_Queue::respond_and_run( $signed[0], $signed[1] );
		}
		$response = new WP_REST_Response( array( '__lhc_raw' => $signed[0] ), 200 );
		$response->header( self::SIGNATURE, $signed[1] );
		$response->header( 'Cache-Control', 'no-store' );
		return $response;
	}

	/**
	 * Checks and executes a signed command, pushed by Lighthouse or fetched in pull mode.
	 *
	 * @param string $raw       Exact bytes of the command.
	 * @param string $signature Detached signature.
	 * @param bool   $pull      Whether the command was fetched in pull mode.
	 * @param int    $expect    Slot the command has to belong to; 0 accepts every connection.
	 * @return array{0:string,1:string}|null Signed answer, or null when the command is not authentic.
	 */
	public static function process( $raw, $signature, $pull, $expect = 0 ) {
		$raw = (string) $raw;
		if ( '' === $raw || '' === $signature || strlen( $raw ) > 1048576 ) {
			return null;
		}

		// Regular commands are signed by the instance key. Only a rekey statement may
		// be signed by the offline recovery key that was pinned during pairing.
		$signer = LHC_State::slot_for_signature( $raw, $signature );
		if ( null === $signer || ( $expect && $signer[0] !== (int) $expect ) ) {
			return null;
		}
		// The rest of the request belongs to this connection.
		LHC_State::use_slot( $signer[0] );
		$by_instance = 'instance' === $signer[1];
		$by_recovery = 'recovery' === $signer[1];

		$command = json_decode( $raw, true );
		if ( ! is_array( $command ) || ! isset( $command['cmd'], $command['site'], $command['nonce'], $command['iat'], $command['exp'] ) ) {
			return null;
		}
		$name = (string) $command['cmd'];
		$args = isset( $command['args'] ) && is_array( $command['args'] ) ? $command['args'] : array();
		if ( (string) $command['site'] !== (string) LHC_State::value( 'site_id' ) ) {
			return null;
		}
		if ( $by_recovery !== ( 'rekey' === $name ) ) {
			return null;
		}
		if ( $by_instance && ( ! isset( $command['instance'] ) || (string) $command['instance'] !== (string) LHC_State::value( 'instance_id' ) ) ) {
			return null;
		}

		$actor = isset( $command['actor'] ) ? sanitize_text_field( (string) $command['actor'] ) : '';
		$now   = time();
		$iat   = (int) $command['iat'];
		$exp   = (int) $command['exp'];
		if ( $exp < $now || $iat > $now + self::MAX_SKEW || ( $exp - $iat ) > self::MAX_LIFETIME ) {
			LHC_State::log( $name, $actor, false, __( 'Time window invalid', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'CLOCK', __( 'The time window of the command is invalid.', 'lighthouse-connector' ) );
		}
		if ( ! LHC_State::use_nonce( (string) $command['nonce'], $exp + self::MAX_SKEW ) ) {
			LHC_State::log( $name, $actor, false, __( 'Repeated command rejected', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'REPLAY', __( 'The command was already carried out.', 'lighthouse-connector' ) );
		}

		if ( $by_recovery ) {
			return self::rekey( $command, $args, $actor );
		}

		if ( ! LHC_State::is_approved() ) {
			LHC_State::log( $name, $actor, false, __( 'Connection not approved yet', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'NOT_APPROVED', __( 'The primary instance of the site has not approved this connection yet.', 'lighthouse-connector' ) );
		}
		$cap = LHC_Commands::required_cap( $name, $args );
		if ( null === $cap ) {
			return self::answer( $command, false, 'UNKNOWN', __( 'The connector does not know this command.', 'lighthouse-connector' ) );
		}
		if ( LHC_Commands::primary_only( $name, $args ) && ! LHC_State::is_primary() ) {
			LHC_State::log( $name, $actor, false, __( 'Only for the primary instance', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'PRIMARY_ONLY', __( 'On this site, only the primary instance may do this.', 'lighthouse-connector' ) );
		}
		if ( '' !== $cap && ! LHC_State::has_cap( $cap ) ) {
			LHC_State::log( $name, $actor, false, __( 'Not allowed', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'NOT_ALLOWED', __( 'This site does not allow the action.', 'lighthouse-connector' ) );
		}

		// Changing commands that Lighthouse pushes are queued: they finish even when the
		// connection breaks, and the result is reported separately.
		if ( ! $pull && LHC_Queue::queueable( $name ) ) {
			LHC_Queue::add( $command );
			self::$queued = true;
			return self::answer( $command, true, 'QUEUED', '', array( 'queued' => true ) );
		}
		return self::execute( $command, (bool) $pull );
	}

	/**
	 * Executes a verified command and returns the signed answer.
	 *
	 * @param array $command  Verified envelope.
	 * @param bool  $deferred Whether nobody waits for the answer in this request (pull mode, queue).
	 * @return array{0:string,1:string}
	 */
	public static function execute( array $command, $deferred ) {
		$name  = (string) $command['cmd'];
		$args  = isset( $command['args'] ) && is_array( $command['args'] ) ? $command['args'] : array();
		$actor = isset( $command['actor'] ) ? sanitize_text_field( (string) $command['actor'] ) : '';
		$cap   = LHC_Commands::required_cap( $name, $args );
		// The capability is checked again: a local administrator may have withdrawn it while the command waited.
		if ( null === $cap || ( '' !== $cap && ! LHC_State::has_cap( $cap ) ) ) {
			LHC_State::log( $name, $actor, false, __( 'Not allowed', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'NOT_ALLOWED', __( 'This site does not allow the action.', 'lighthouse-connector' ) );
		}
		if ( LHC_Commands::primary_only( $name, $args ) && ! LHC_State::is_primary() ) {
			LHC_State::log( $name, $actor, false, __( 'Only for the primary instance', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'PRIMARY_ONLY', __( 'On this site, only the primary instance may do this.', 'lighthouse-connector' ) );
		}

		// From here on the command is authentic. If PHP dies while it runs (for example
		// because a freshly activated plugin has a fatal error), the answer is still
		// signed and an interrupted update is rolled back.
		self::$current = array(
			'command' => $command,
			'name'    => $name,
			'actor'   => $actor,
			'pull'    => (bool) $deferred,
			'slot'    => LHC_State::slot(),
		);
		add_filter( 'wp_die_json_handler', array( __CLASS__, 'fatal_handler' ) );
		add_filter( 'wp_die_handler', array( __CLASS__, 'fatal_handler' ) );
		if ( ! self::$shutdown_registered ) {
			register_shutdown_function( array( __CLASS__, 'on_shutdown' ) );
			self::$shutdown_registered = true;
		}

		// Lighthouse may update or deactivate the connector itself while a command runs.
		LHC_Guard::$bypass = true;
		$result            = LHC_Commands::run( $name, $args, $actor );
		LHC_Guard::$bypass = false;

		remove_filter( 'wp_die_json_handler', array( __CLASS__, 'fatal_handler' ) );
		remove_filter( 'wp_die_handler', array( __CLASS__, 'fatal_handler' ) );
		// A command may have removed its own connection; nothing is written back then.
		if ( in_array( LHC_State::slot(), LHC_State::slots(), true ) ) {
			LHC_State::update( array( 'last_contact' => time() ) );
		}

		if ( is_wp_error( $result ) ) {
			LHC_State::log( $name, $actor, false, $result->get_error_message() );
			$data = $result->get_error_data();
			return self::answer( $command, false, strtoupper( str_replace( 'lhc_', '', (string) $result->get_error_code() ) ), $result->get_error_message(), is_array( $data ) ? $data : null );
		}
		// Loading choices while somebody types changes nothing and would only crowd the log.
		// Neither would the pieces of a file that is read or written; its first or last piece is noted.
		if ( 'settings.options' !== $name && empty( $result['quiet'] ) ) {
			LHC_State::log( $name, $actor, true, isset( $result['message'] ) ? $result['message'] : '' );
		}
		return self::answer( $command, true, '', '', $result );
	}

	/**
	 * Whether a command of Lighthouse is being executed right now.
	 *
	 * @return bool
	 */
	public static function running() {
		return null !== self::$current;
	}

	/**
	 * Returns the handler WordPress calls when it stops the request.
	 *
	 * @return callable
	 */
	public static function fatal_handler() {
		return array( __CLASS__, 'emit_fatal' );
	}

	/**
	 * Shutdown hook for sites where the WordPress fatal error handler is disabled.
	 */
	public static function on_shutdown() {
		$error = error_get_last();
		if ( null !== self::$current && $error && in_array( $error['type'], array( E_ERROR, E_PARSE, E_CORE_ERROR, E_COMPILE_ERROR, E_USER_ERROR ), true ) ) {
			self::emit_fatal();
		}
	}

	/**
	 * Sends a signed error answer when the request is stopped while a command runs:
	 * after a fatal PHP error, or when some code calls wp_die(). An interrupted
	 * update is rolled back first.
	 *
	 * @param string|WP_Error $message Message passed to wp_die(), if any.
	 */
	public static function emit_fatal( $message = '' ) {
		if ( null === self::$current ) {
			return;
		}
		$current       = self::$current;
		self::$current = null;
		LHC_State::use_slot( $current['slot'] );
		$rolled_back = LHC_Installer::restore_pending();
		$error       = error_get_last();
		$fatal       = $error && in_array( $error['type'], array( E_ERROR, E_PARSE, E_CORE_ERROR, E_COMPILE_ERROR, E_USER_ERROR ), true );
		if ( $fatal ) {
			$detail = sprintf( __( 'PHP error: %s', 'lighthouse-connector' ), wp_strip_all_tags( $error['message'] ) );
		} elseif ( is_wp_error( $message ) ) {
			$detail = wp_strip_all_tags( $message->get_error_message() );
		} else {
			$detail = is_string( $message ) && '' !== $message ? wp_strip_all_tags( $message ) : __( 'unknown cause', 'lighthouse-connector' );
		}
		$detail = str_replace( ABSPATH, '', mb_substr( $detail, 0, 240 ) );
		$text   = sprintf( __( 'The run was cancelled: %s', 'lighthouse-connector' ), $detail ) . ( $rolled_back ? ' ' . __( 'The previous version was restored.', 'lighthouse-connector' ) : '' );
		LHC_State::log( $current['name'], $current['actor'], false, $text );

		list( $body, $signature ) = self::signed_body( $current['command'], false, 'FATAL', $text );
		if ( ! empty( $current['pull'] ) ) {
			// Nobody waits for this request: the answer is kept and delivered right away; should
			// that fail, it goes out with the next run of the queue or the next poll.
			LHC_Pull::keep( $body, $signature );
			if ( LHC_Pull::active() ) {
				// In polling mode Lighthouse answers a result with the next command; that
				// belongs into a request that can still carry it out.
				LHC_Pull::run_soon();
			} else {
				LHC_Pull::deliver( $body, $signature );
			}
			if ( ! wp_next_scheduled( LHC_Queue::HOOK ) && ( LHC_Queue::entries() || LHC_Pull::pending() ) ) {
				wp_schedule_single_event( time() + MINUTE_IN_SECONDS, LHC_Queue::HOOK );
			}
			if ( ! $fatal ) {
				exit;
			}
			return;
		}
		if ( ! headers_sent() ) {
			status_header( 200 );
			header( 'Content-Type: application/json; charset=utf-8' );
			header( self::SIGNATURE . ': ' . $signature );
			header( 'Cache-Control: no-store' );
		}
		echo $body; // phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- signed JSON.
		if ( ! $fatal ) {
			// A regular wp_die() expects its handler to end the request.
			exit;
		}
	}

	/**
	 * Checks a login ticket of a site in pull mode. Lighthouse signs it like a command; the
	 * browser only carries it. It is valid for one minute and only once.
	 *
	 * @param string $ticket    JSON of the ticket.
	 * @param string $signature Signature of the instance key.
	 * @return array|null Entry with the actor and the slot of the connection, or null.
	 */
	private static function check_ticket( $ticket, $signature ) {
		$signer = strlen( $ticket ) > 4096 ? null : LHC_State::slot_for_signature( $ticket, $signature );
		if ( null === $signer || 'instance' !== $signer[1] ) {
			return null;
		}
		LHC_State::use_slot( $signer[0] );
		$data = json_decode( $ticket, true );
		$now  = time();
		if ( ! is_array( $data ) || ! isset( $data['cmd'], $data['site'], $data['instance'], $data['nonce'], $data['iat'], $data['exp'] )
			|| 'login' !== $data['cmd']
			|| (string) $data['site'] !== (string) LHC_State::value( 'site_id' )
			|| (string) $data['instance'] !== (string) LHC_State::value( 'instance_id' )
			|| (int) $data['exp'] < $now || (int) $data['iat'] > $now + self::MAX_SKEW || ( (int) $data['exp'] - (int) $data['iat'] ) > 120
			|| ! LHC_State::use_nonce( (string) $data['nonce'], (int) $data['exp'] + self::MAX_SKEW ) ) {
			return null;
		}
		return array(
			'actor' => isset( $data['actor'] ) ? sanitize_text_field( (string) $data['actor'] ) : '',
			'to'    => isset( $data['args']['to'] ) && is_string( $data['args']['to'] ) ? $data['args']['to'] : '',
			'embed' => ! empty( $data['args']['embed'] ),
			'slot'  => $signer[0],
			'email' => isset( $data['args']['as_email'] ) ? sanitize_email( (string) $data['args']['as_email'] ) : '',
			'frame' => isset( $data['args']['frame_origin'] ) ? LHC_Embed::clean_origin( (string) $data['args']['frame_origin'] ) : '',
		);
	}

	/**
	 * Address of the backend screen a login leads to. Only a fixed set of screens can be
	 * named; everything else ends on the dashboard.
	 *
	 * @param string $to Screen relative to wp-admin, as named in the signed command or ticket.
	 * @return string
	 */
	public static function admin_target( $to ) {
		// A page or post as visitors see it; drafts as preview.
		if ( is_string( $to ) && preg_match( '/^view\?post=(\d+)$/', $to, $m ) ) {
			$post = get_post( (int) $m[1] );
			if ( $post && in_array( $post->post_type, array( 'page', 'post' ), true ) ) {
				$link = 'publish' === $post->post_status ? get_permalink( $post ) : get_preview_post_link( $post );
				if ( $link ) {
					return $link;
				}
			}
			return home_url( '/' );
		}
		if ( 'home' === $to ) {
			return home_url( '/' );
		}
		$allowed = '/^(post\.php\?post=\d+&action=edit|post-new\.php(\?post_type=page)?|edit\.php(\?post_type=page)?|upload\.php(\?item=\d+)?|users\.php|user-edit\.php\?user_id=\d+|user-new\.php|plugins\.php|themes\.php|options-general\.php|update-core\.php|site-health\.php|nav-menus\.php|widgets\.php|customize\.php|site-editor\.php)$/';
		if ( is_string( $to ) && ( preg_match( $allowed, $to ) || LHC_Menu::allows( $to ) ) ) {
			return admin_url( $to );
		}
		return admin_url();
	}

	/**
	 * Moves the site to a new instance key. Only reachable with a statement signed by
	 * the recovery key; a counter prevents the replay of older statements.
	 *
	 * @param array  $command Verified envelope.
	 * @param array  $args    Arguments: instance, instance_key, url, counter.
	 * @param string $actor   Person who triggered it.
	 * @return WP_REST_Response
	 */
	private static function rekey( array $command, array $args, $actor ) {
		$counter = isset( $args['counter'] ) ? (int) $args['counter'] : 0;
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode
		$key = isset( $args['instance_key'] ) ? base64_decode( (string) $args['instance_key'], true ) : false;
		$url = isset( $args['url'] ) ? esc_url_raw( (string) $args['url'] ) : '';
		if ( $counter <= (int) LHC_State::value( 'rekey_counter', 0 ) || false === $key || SODIUM_CRYPTO_SIGN_PUBLICKEYBYTES !== strlen( $key ) || empty( $args['instance'] ) || '' === $url ) {
			LHC_State::log( 'rekey', $actor, false, __( 'Invalid key change rejected', 'lighthouse-connector' ) );
			return self::answer( $command, false, 'REKEY_REJECTED', __( 'The key change is invalid.', 'lighthouse-connector' ) );
		}
		// Every connection keeps a key of its own: the key decides which connection a command belongs to.
		foreach ( LHC_State::paired_slots() as $other ) {
			if ( $other !== LHC_State::slot() && hash_equals( (string) LHC_State::state_of( $other, 'instance_key' ), (string) $args['instance_key'] ) ) {
				LHC_State::log( 'rekey', $actor, false, __( 'Key of another connection rejected', 'lighthouse-connector' ) );
				return self::answer( $command, false, 'REKEY_REJECTED', __( 'The key change is invalid.', 'lighthouse-connector' ) );
			}
		}
		LHC_State::update(
			array(
				'instance_id'   => sanitize_text_field( (string) $args['instance'] ),
				'instance_key'  => (string) $args['instance_key'],
				'url'           => untrailingslashit( $url ),
				'rekey_counter' => $counter,
			)
		);
		LHC_State::log( 'rekey', $actor, true, __( 'Instance key changed', 'lighthouse-connector' ) );
		return self::answer( $command, true, '', '', array( 'message' => __( 'Instance key changed.', 'lighthouse-connector' ) ) );
	}

	/**
	 * The WordPress account with the address Lighthouse names for the person, if there is one.
	 * Technical users of other connections are never taken.
	 *
	 * @param string $email Address.
	 * @return WP_User|null
	 */
	private static function own_account( $email ) {
		if ( '' === $email || ! is_email( $email ) ) {
			return null;
		}
		$user = get_user_by( 'email', $email );
		if ( ! $user || in_array( (int) $user->ID, array_map( 'intval', LHC_Tech_User::ids() ), true ) ) {
			return null;
		}
		return $user;
	}

	/**
	 * Exchanges a one-time token or a signed ticket for a session. Where the connection allows
	 * signing in as the Lighthouse user, that is its technical user; otherwise it is the person's
	 * own account, found by the address Lighthouse names, and without a matching account the login
	 * page of the site opens.
	 *
	 * @param WP_REST_Request $request Request.
	 * @return WP_REST_Response|void
	 */
	public static function handle_login( WP_REST_Request $request ) {
		if ( ! LHC_State::any_paired() ) {
			return self::reject();
		}
		$ticket = (string) $request->get_param( 'ticket' );
		if ( '' !== $ticket ) {
			$entry = self::check_ticket( $ticket, (string) $request->get_param( 'signature' ) );
		} else {
			$token = (string) $request->get_param( 'token' );
			if ( ! preg_match( '/^[a-f0-9]{64}$/', $token ) ) {
				return self::reject();
			}
			$key   = 'lhc_lt_' . hash( 'sha256', $token );
			$entry = get_transient( $key );
			delete_transient( $key );
		}
		// The session belongs to the connection that asked for it: its capability, its technical user.
		$slot = is_array( $entry ) && isset( $entry['slot'] ) ? (int) $entry['slot'] : 0;
		if ( ! $slot || ! in_array( $slot, LHC_State::paired_slots( true ), true ) ) {
			return self::reject();
		}
		LHC_State::use_slot( $slot );
		if ( ! LHC_State::has_cap( 'login' ) ) {
			return self::reject();
		}
		$embed = ! empty( $entry['embed'] );
		if ( $embed && ! LHC_Embed::available() ) {
			LHC_Embed::note( 'off', sprintf( __( 'Sign-in for the frame rejected: %s', 'lighthouse-connector' ), implode( ', ', LHC_Embed::missing() ) ) );
			return self::reject();
		}
		if ( $embed ) {
			LHC_Embed::start( isset( $entry['frame'] ) ? (string) $entry['frame'] : '' );
		}
		$actor  = isset( $entry['actor'] ) ? $entry['actor'] : '';
		$target = self::admin_target( isset( $entry['to'] ) ? $entry['to'] : '' );
		nocache_headers();
		if ( LHC_State::has_cap( 'login_tech' ) ) {
			$tech = LHC_Tech_User::ensure();
			if ( is_wp_error( $tech ) || ! $tech ) {
				return self::reject();
			}
			wp_clear_auth_cookie();
			wp_set_current_user( (int) $tech );
			LHC_Activity::$lighthouse_by = (string) $actor;
			wp_set_auth_cookie( (int) $tech, false, is_ssl() );
			LHC_Activity::signed_in_from_lighthouse( get_userdata( (int) $tech ), $actor, $embed );
			LHC_State::log( 'login', $actor, true, $embed ? __( 'Backend session opened in Lighthouse as the Lighthouse user', 'lighthouse-connector' ) : __( 'Backend session opened as the Lighthouse user', 'lighthouse-connector' ) );
			wp_safe_redirect( $target );
			exit;
		}
		// Only the person's own account: what happens in the backend stays theirs.
		$own = self::own_account( isset( $entry['email'] ) ? (string) $entry['email'] : '' );
		if ( ! $own ) {
			LHC_State::log( 'login', $actor, true, __( 'Backend opened without a matching account: sign-in on the site', 'lighthouse-connector' ) );
			wp_safe_redirect( wp_login_url( $target ) );
			exit;
		}
		wp_clear_auth_cookie();
		wp_set_current_user( $own->ID );
		LHC_Activity::$lighthouse_by = (string) $actor;
		wp_set_auth_cookie( $own->ID, false, is_ssl() );
		LHC_Activity::signed_in_from_lighthouse( $own, $actor, $embed );
		LHC_State::log( 'login', $actor, true, sprintf( $embed ? __( 'Backend session opened in Lighthouse as %s', 'lighthouse-connector' ) : __( 'Backend session opened as %s', 'lighthouse-connector' ), $own->user_login ) );
		wp_safe_redirect( $target );
		exit;
	}
}
