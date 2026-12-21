<?php
/**
 * Backend sessions inside a frame of Lighthouse.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Lets the coupled Lighthouse instance show the backend of this site inside its own page.
 *
 * WordPress forbids framing its backend, and browsers do not send the session cookies of a
 * site that is shown inside another one. Both is lifted only for a session Lighthouse opened
 * for embedding, and only towards the address of the coupled instance:
 * - Such a session carries a marker cookie. Requests with the marker name the address of
 *   Lighthouse as the one frame ancestor besides the site itself, in place of what WordPress
 *   and plugins declare for frames; nobody else may frame the site.
 * - Its cookies are marked for use inside that frame (SameSite=None, Secure, Partitioned), so
 *   they exist only below the Lighthouse page and not in a normal visit of this site.
 * The capability "embed" switches all of this on; without it nothing here takes effect.
 */
class LHC_Embed {

	const COOKIE = 'lhc_embed';
	const LOG    = 'lhc_embed_log';
	// Further addresses that may frame a session, named by the instance the site is coupled with
	// for a Lighthouse that shows its sites (a coupled instance); key => [origin, expiry].
	const ORIGINS = 'lhc_embed_origins';
	// Size of the headers of the last sign-in for a frame: [bytes, time].
	const HEADER = 'lhc_embed_header';
	// Many proxies (Nginx by default) keep the headers of an answer in a buffer of 4 KB and answer
	// with 502 when they do not fit.
	const HEADER_LIMIT = 4096;

	/**
	 * Whether this request already prepared its headers.
	 *
	 * @var bool
	 */
	private static $active = false;

	/**
	 * Connection whose Lighthouse frames this request.
	 *
	 * @var int
	 */
	private static $slot = 0;

	/**
	 * A further address that frames this request, if the session was opened for one.
	 *
	 * @var string
	 */
	private static $extra = '';

	/**
	 * Whether this request is the sign-in that opens the session in the frame.
	 *
	 * @var bool
	 */
	private static $starting = false;

	/**
	 * Recognises requests of an embedded session.
	 */
	public static function init() {
		add_action( 'plugins_loaded', array( __CLASS__, 'maybe_activate' ), 1 );
	}

	/**
	 * Origin of the coupled Lighthouse instance, or an empty string.
	 *
	 * @return string
	 */
	public static function origin() {
		$parts = wp_parse_url( (string) LHC_State::value( 'url' ) );
		if ( empty( $parts['scheme'] ) || empty( $parts['host'] ) || ! in_array( $parts['scheme'], array( 'http', 'https' ), true ) ) {
			return '';
		}
		return $parts['scheme'] . '://' . $parts['host'] . ( isset( $parts['port'] ) ? ':' . (int) $parts['port'] : '' );
	}

	/**
	 * Whether cookies for a frame can work here: browsers accept them over HTTPS only,
	 * apart from the local machine.
	 *
	 * @return bool
	 */
	public static function secure() {
		// Behind a proxy that ends HTTPS, WordPress may not see it; the address of the site tells.
		if ( is_ssl() || 'https' === wp_parse_url( home_url(), PHP_URL_SCHEME ) ) {
			return true;
		}
		$host = strtolower( (string) wp_parse_url( home_url(), PHP_URL_HOST ) );
		return in_array( $host, array( 'localhost', '127.0.0.1', '[::1]' ), true );
	}

	/**
	 * Whether embedding is available on this site.
	 *
	 * @return bool
	 */
	public static function available() {
		return LHC_State::is_paired() && LHC_State::has_cap( 'embed' ) && LHC_State::has_cap( 'login' ) && '' !== self::origin() && self::secure();
	}

	/**
	 * Prepares a request that belongs to an embedded session.
	 */
	public static function maybe_activate() {
		if ( ! isset( $_COOKIE[ self::COOKIE ] ) ) {
			return;
		}
		// The marker names the connection that opened the frame; only its Lighthouse may show the site.
		$value = sanitize_text_field( wp_unslash( $_COOKIE[ self::COOKIE ] ) );
		$slot  = self::slot_of( $value );
		// "slot.hash" for the coupled instance, "slot.hash.key" for a further address it named.
		$parts = explode( '.', $value );
		$key   = 3 === count( $parts ) ? $parts[2] : '';
		$base  = 3 === count( $parts ) ? $parts[0] . '.' . $parts[1] : $value;
		if ( ! $slot || ! in_array( $slot, LHC_State::paired_slots( true ), true ) || ! hash_equals( self::marker( $slot ), $base ) ) {
			self::note( 'marker', __( 'Sign-in token invalid or outdated', 'lighthouse-connector' ) );
			return;
		}
		if ( '' !== $key ) {
			$extra = self::extra_origin( $key );
			if ( '' === $extra ) {
				self::note( 'marker', __( 'Approval for the further address expired', 'lighthouse-connector' ) );
				return;
			}
			self::$extra = $extra;
		}
		if ( LHC_State::in_slot( $slot, array( __CLASS__, 'available' ) ) ) {
			self::$slot = $slot;
			self::activate();
			self::note( 'request', sprintf( __( 'Request in the frame with session: %s', 'lighthouse-connector' ), self::path() ) );
		} else {
			self::note( 'off', sprintf( __( 'Request in the frame, but embedding is not available: %s', 'lighthouse-connector' ), implode( ', ', self::missing() ) ) );
		}
	}

	/**
	 * Slot a marker names: the part before the dot. The value as a whole must not be read as a
	 * number, because a hash that starts with digits and an "e" would turn it into another one.
	 *
	 * @param string $value Value of the marker cookie.
	 * @return int Slot, or 0.
	 */
	public static function slot_of( $value ) {
		$head = strstr( (string) $value, '.', true );
		return ( false !== $head && '' !== $head && ctype_digit( $head ) ) ? (int) $head : 0;
	}

	/**
	 * Value of the marker cookie for a connection.
	 *
	 * @param int $slot Slot.
	 * @return string
	 */
	private static function marker( $slot ) {
		return (int) $slot . '.' . wp_hash( 'lhc_embed|' . (int) $slot . '|' . LHC_State::state_of( $slot, 'site_id' ) );
	}

	/**
	 * Origin of the Lighthouse that frames this request.
	 *
	 * @return string
	 */
	private static function framing_origin() {
		return self::$slot ? (string) LHC_State::in_slot( self::$slot, array( __CLASS__, 'origin' ) ) : '';
	}

	/**
	 * Marks the session that is being opened as embedded.
	 */
	public static function start( $frame = '' ) {
		self::$slot  = LHC_State::slot();
		self::$extra = self::clean_origin( $frame );
		$value       = self::marker( self::$slot );
		if ( '' !== self::$extra && self::$extra !== self::origin() ) {
			$value .= '.' . self::remember_origin( self::$extra );
			self::note( 'login', sprintf( __( 'Sign-in for the frame accepted (for %s)', 'lighthouse-connector' ), self::$extra ) );
		} else {
			self::$extra = '';
			self::note( 'login', __( 'Sign-in for the frame accepted', 'lighthouse-connector' ) );
		}
		self::$starting = true;
		self::activate();
		$secure = is_ssl();
		setcookie( self::COOKIE, $value, 0, COOKIEPATH, COOKIE_DOMAIN, $secure, true );
		if ( SITECOOKIEPATH !== COOKIEPATH ) {
			setcookie( self::COOKIE, $value, 0, SITECOOKIEPATH, COOKIE_DOMAIN, $secure, true );
		}
	}

	/**
	 * Replaces the frame ban, marks cookies for the frame and tells the frame what happens.
	 */
	private static function activate() {
		if ( self::$active ) {
			return;
		}
		self::$active = true;
		// WordPress registers its frame ban late; what it sends anyway is replaced in headers().
		header_register_callback( array( __CLASS__, 'headers' ) );
		foreach ( array( 'admin_head', 'login_head', 'wp_head' ) as $hook ) {
			add_action( $hook, array( __CLASS__, 'script' ), 1 );
		}
	}

	/**
	 * Runs right before the headers leave.
	 */
	public static function headers() {
		$origin = self::framing_origin();
		if ( '' === $origin ) {
			return;
		}
		header_remove( 'X-Frame-Options' );
		// Every policy keeps its other directives; only who may frame the site is set anew.
		// Headers the web server adds on its own are out of reach here.
		$allowed  = "frame-ancestors 'self' " . $origin . ( '' !== self::$extra ? ' ' . self::$extra : '' );
		$policies = array();
		$cookies  = array();
		foreach ( headers_list() as $line ) {
			if ( 0 === stripos( $line, 'Set-Cookie:' ) ) {
				$cookies[] = trim( substr( $line, 11 ) );
			} elseif ( 0 === stripos( $line, 'Content-Security-Policy:' ) ) {
				$kept = array();
				foreach ( explode( ';', substr( $line, 24 ) ) as $directive ) {
					$directive = trim( $directive );
					if ( '' !== $directive && 0 !== stripos( $directive, 'frame-ancestors' ) ) {
						$kept[] = $directive;
					}
				}
				if ( $kept ) {
					$policies[] = implode( '; ', $kept );
				}
			}
		}
		header_remove( 'Content-Security-Policy' );
		foreach ( $policies as $policy ) {
			header( 'Content-Security-Policy: ' . $policy, false );
		}
		header( 'Content-Security-Policy: ' . $allowed, false );

		if ( ! $cookies ) {
			return;
		}
		header_remove( 'Set-Cookie' );
		foreach ( $cookies as $cookie ) {
			// The sign-in starts the frame with a store of its own: there is nothing to delete, and
			// the deletions WordPress sends would only make the answer bigger.
			if ( self::$starting && preg_match( '/;\s*Max-Age=(0|-\d+)\s*(;|$)/i', $cookie ) ) {
				continue;
			}
			$cookie = preg_replace( '/;\s*(SameSite=[^;]*|Secure|Partitioned)(?=;|$)/i', '', $cookie );
			header( 'Set-Cookie: ' . $cookie . '; Secure; SameSite=None; Partitioned', false );
		}
		if ( self::$starting ) {
			self::measure();
		}
	}

	/**
	 * Notes how big the headers of the sign-in are; too big for the proxy in front of the site
	 * means a 502 in the frame instead of the backend.
	 */
	private static function measure() {
		$bytes = 0;
		foreach ( headers_list() as $line ) {
			$bytes += strlen( $line ) + 2;
		}
		update_option( self::HEADER, array( $bytes, time() ), false );
		if ( $bytes > self::HEADER_LIMIT - 512 ) {
			self::note( 'login', sprintf( __( 'Sign-in answer with %d bytes of headers', 'lighthouse-connector' ), $bytes ) );
		}
	}

	/**
	 * Tells the surrounding Lighthouse page that a screen is ready or being left.
	 * The message goes to the address of the coupled instance only.
	 */
	public static function script() {
		$origin = '' !== self::$extra ? self::$extra : self::framing_origin();
		if ( '' === $origin ) {
			return;
		}
		$state = 'login_head' === current_action() ? 'signed-out' : 'ready';
		printf(
			'<script>(function(){if(window.parent===window){return;}var o=%s;function tell(s){try{window.parent.postMessage({lighthouse:"frame",state:s,url:location.href,title:document.title},o);}catch(e){}}tell(%s);window.addEventListener("beforeunload",function(){tell("loading");});})();</script>' . "\n",
			wp_json_encode( $origin ),
			wp_json_encode( $state )
		);
	}

	/* ------------------------------------------------------------------ diagnosis */

	/**
	 * What keeps embedding from being available, as short phrases.
	 *
	 * @return string[]
	 */
	public static function missing() {
		$out = array();
		if ( ! LHC_State::is_paired() ) {
			$out[] = __( 'not paired', 'lighthouse-connector' );
		}
		if ( ! LHC_State::has_cap( 'embed' ) ) {
			$out[] = __( 'Module “Embed backend” switched off', 'lighthouse-connector' );
		}
		if ( ! LHC_State::has_cap( 'login' ) ) {
			$out[] = __( 'Module “Backend sign-in” switched off', 'lighthouse-connector' );
		}
		if ( '' === self::origin() ) {
			$out[] = __( 'Address of Lighthouse unknown', 'lighthouse-connector' );
		}
		if ( ! self::secure() ) {
			$out[] = __( 'no HTTPS', 'lighthouse-connector' );
		}
		return $out;
	}

	/**
	 * The path of the current request, without its query.
	 *
	 * @return string
	 */
	private static function path() {
		$uri = isset( $_SERVER['REQUEST_URI'] ) ? sanitize_text_field( wp_unslash( $_SERVER['REQUEST_URI'] ) ) : '';
		return substr( (string) strtok( $uri, '?' ), 0, 120 );
	}

	/**
	 * Notes what happened with embedded sessions, for the diagnosis in Lighthouse. Requests of a
	 * session are noted at most once a minute; the list keeps the last 20 entries.
	 *
	 * @param string $kind What happened: login, request, marker, off.
	 * @param string $text Description.
	 */
	public static function note( $kind, $text ) {
		$log  = get_option( self::LOG, array() );
		$log  = is_array( $log ) ? $log : array();
		$last = end( $log );
		if ( 'login' !== $kind && is_array( $last ) && $last['kind'] === $kind && time() - (int) $last['at'] < 60 ) {
			return;
		}
		$log[] = array(
			'at'   => time(),
			'kind' => $kind,
			'text' => substr( (string) $text, 0, 200 ),
		);
		update_option( self::LOG, self::within_period( $log ), false );
	}

	/**
	 * Drops notes that are older than the retention period of the log or beyond the last 20.
	 *
	 * @param array $log Notes, oldest first.
	 * @return array
	 */
	private static function within_period( array $log ) {
		$oldest = LHC_State::log_oldest();
		$kept   = array();
		foreach ( $log as $entry ) {
			if ( is_array( $entry ) && isset( $entry['at'] ) && (int) $entry['at'] >= $oldest ) {
				$kept[] = $entry;
			}
		}
		return array_slice( $kept, -20 );
	}

	/**
	 * Applies the retention period to the notes when no new one is written.
	 */
	public static function prune_log() {
		$log = get_option( self::LOG, array() );
		if ( is_array( $log ) && $log ) {
			$kept = self::within_period( $log );
			if ( count( $kept ) !== count( $log ) ) {
				update_option( self::LOG, $kept, false );
			}
		}
	}

	/**
	 * Everything Lighthouse needs to tell why a frame stays empty.
	 *
	 * @return array
	 */
	public static function diagnose() {
		$log     = get_option( self::LOG, array() );
		$header  = get_option( self::HEADER, array() );
		$origins = array();
		$list    = get_option( self::ORIGINS, array() );
		foreach ( is_array( $list ) ? $list : array() as $entry ) {
			if ( is_array( $entry ) && (int) $entry[1] >= time() ) {
				$origins[] = self::clean_origin( (string) $entry[0] );
			}
		}
		return array(
			'origins'      => array_values( array_filter( $origins ) ),
			'header_bytes' => is_array( $header ) && isset( $header[0] ) ? (int) $header[0] : 0,
			'header_at'    => is_array( $header ) && isset( $header[1] ) ? (int) $header[1] : 0,
			'available'    => self::available(),
			'missing'      => self::missing(),
			'origin'       => self::origin(),
			'is_ssl'       => is_ssl(),
			'home'         => home_url(),
			'log'          => is_array( $log ) ? array_values( $log ) : array(),
			'now'          => time(),
		);
	}

	/* ------------------------------------------------------------------ further addresses */

	/**
	 * An address reduced to scheme, host and port, or "" when it is none.
	 *
	 * @param string $url Address.
	 * @return string
	 */
	public static function clean_origin( $url ) {
		$parts = wp_parse_url( trim( (string) $url ) );
		if ( empty( $parts['scheme'] ) || empty( $parts['host'] ) || ! in_array( $parts['scheme'], array( 'http', 'https' ), true ) || preg_match( '/[^A-Za-z0-9.\-\[\]:]/', $parts['host'] ) ) {
			return '';
		}
		return $parts['scheme'] . '://' . strtolower( $parts['host'] ) . ( isset( $parts['port'] ) ? ':' . (int) $parts['port'] : '' );
	}

	/**
	 * Remembers a further address for twelve hours and returns its key.
	 *
	 * @param string $origin Address.
	 * @return string
	 */
	private static function remember_origin( $origin ) {
		$key  = substr( wp_hash( 'lhc_embed_origin|' . $origin ), 0, 16 );
		$list = get_option( self::ORIGINS, array() );
		$list = is_array( $list ) ? $list : array();
		$now  = time();
		foreach ( $list as $k => $entry ) {
			if ( ! is_array( $entry ) || (int) $entry[1] < $now ) {
				unset( $list[ $k ] );
			}
		}
		$list[ $key ] = array( $origin, $now + 12 * HOUR_IN_SECONDS );
		update_option( self::ORIGINS, array_slice( $list, -10, null, true ), false );
		return $key;
	}

	/**
	 * The further address behind a key, if it is still valid.
	 *
	 * @param string $key Key.
	 * @return string
	 */
	private static function extra_origin( $key ) {
		$list = get_option( self::ORIGINS, array() );
		if ( ! is_array( $list ) || ! isset( $list[ $key ] ) || ! is_array( $list[ $key ] ) || (int) $list[ $key ][1] < time() ) {
			return '';
		}
		return self::clean_origin( (string) $list[ $key ][0] );
	}
}
