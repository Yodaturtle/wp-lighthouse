<?php
/**
 * Security headers.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Sends the usual security headers of a site, chosen by switches and values from fixed lists.
 * They go into the .htaccess of the site, in a block of their own, or are sent by PHP. Before
 * and after every change the site asks for its own front page and keeps only what works: a
 * header that already arrives from in front of the site is not added again, a block that makes
 * the site fail is undone from the backup at once, a block that has no effect is taken out.
 */
class LHC_Headers {

	const OPTION  = 'lhc_headers';
	const STATE   = 'lhc_headers_state';
	const BACKUP  = 'lhc_headers_backup';
	const PROBE   = 'lhc_headers_probe';
	const CHECKED = 'lhc_headers_checked';
	const LOCK    = 'lhc_headers_lock';
	const MARKER  = 'WP Lighthouse';

	/**
	 * The headers, by switch.
	 */
	const NAMES = array(
		'hsts'        => 'Strict-Transport-Security',
		'nosniff'     => 'X-Content-Type-Options',
		'frame'       => 'X-Frame-Options',
		'referrer'    => 'Referrer-Policy',
		'permissions' => 'Permissions-Policy',
	);

	const HSTS_AGES    = array( '86400', '15552000', '31536000' );
	const FRAME_VALUES = array( 'SAMEORIGIN', 'DENY' );
	const METHODS      = array( 'auto', 'htaccess', 'php' );
	const REFERRER     = 'strict-origin-when-cross-origin';
	const PERMISSIONS  = 'camera=(), microphone=(), geolocation=(), payment=(), usb=()';

	/**
	 * Seconds one request to the own front page may take.
	 */
	const PROBE_TIMEOUT = 5;

	/**
	 * Registers the hook that sends the headers assigned to PHP.
	 */
	public static function init() {
		add_action( 'send_headers', array( __CLASS__, 'send' ) );
	}

	/**
	 * The settings as stored, completed with the defaults.
	 *
	 * @return array{on:array<string,bool>,hsts_age:string,hsts_subdomains:bool,frame_value:string,method:string}
	 */
	public static function config() {
		$stored = get_option( self::OPTION, array() );
		$stored = is_array( $stored ) ? $stored : array();
		$on     = array();
		foreach ( array_keys( self::NAMES ) as $key ) {
			$on[ $key ] = ! empty( $stored['on'][ $key ] );
		}
		return array(
			'on'              => $on,
			'hsts_age'        => isset( $stored['hsts_age'] ) && in_array( (string) $stored['hsts_age'], self::HSTS_AGES, true ) ? (string) $stored['hsts_age'] : '31536000',
			'hsts_subdomains' => ! empty( $stored['hsts_subdomains'] ),
			'frame_value'     => isset( $stored['frame_value'] ) && in_array( $stored['frame_value'], self::FRAME_VALUES, true ) ? $stored['frame_value'] : 'SAMEORIGIN',
			'method'          => isset( $stored['method'] ) && in_array( $stored['method'], self::METHODS, true ) ? $stored['method'] : 'auto',
		);
	}

	/**
	 * Whether the site is served over HTTPS; only then is HSTS sent.
	 *
	 * @return bool
	 */
	private static function https() {
		return 'https' === wp_parse_url( home_url( '/' ), PHP_URL_SCHEME );
	}

	/**
	 * The value of a header as the settings give it. Values come only from the fixed lists.
	 *
	 * @param string $key    Switch.
	 * @param array  $config Settings.
	 * @return string
	 */
	public static function value( $key, array $config ) {
		switch ( $key ) {
			case 'hsts':
				return 'max-age=' . $config['hsts_age'] . ( $config['hsts_subdomains'] ? '; includeSubDomains' : '' );
			case 'nosniff':
				return 'nosniff';
			case 'frame':
				return $config['frame_value'];
			case 'referrer':
				return self::REFERRER;
			case 'permissions':
				return self::PERMISSIONS;
		}
		return '';
	}

	/**
	 * The headers that are switched on and can be sent, by switch.
	 *
	 * @param array $config Settings.
	 * @return array<string,string>
	 */
	private static function wanted( array $config ) {
		$out = array();
		foreach ( $config['on'] as $key => $on ) {
			if ( $on && ( 'hsts' !== $key || self::https() ) ) {
				$out[ $key ] = self::value( $key, $config );
			}
		}
		return $out;
	}

	/**
	 * Changes settings. Only switches and values of the fixed lists are taken; then the headers
	 * are set up anew.
	 *
	 * @param array $changes hsts, nosniff, frame, referrer, permissions (bool), hsts_age, hsts_subdomains, frame_value, method.
	 * @return true|WP_Error
	 */
	public static function set( array $changes ) {
		$before = self::config();
		$config = $before;
		foreach ( array_keys( self::NAMES ) as $key ) {
			if ( array_key_exists( $key, $changes ) ) {
				$config['on'][ $key ] = (bool) $changes[ $key ];
			}
		}
		$lists = array(
			'hsts_age'    => self::HSTS_AGES,
			'frame_value' => self::FRAME_VALUES,
			'method'      => self::METHODS,
		);
		foreach ( $lists as $key => $allowed ) {
			if ( ! array_key_exists( $key, $changes ) ) {
				continue;
			}
			if ( ! in_array( (string) $changes[ $key ], $allowed, true ) ) {
				return new WP_Error( 'lhc_headers_value', __( 'The value is not one of the choices.', 'lighthouse-connector' ) );
			}
			$config[ $key ] = (string) $changes[ $key ];
		}
		if ( array_key_exists( 'hsts_subdomains', $changes ) ) {
			$config['hsts_subdomains'] = (bool) $changes['hsts_subdomains'];
		}
		if ( $config === $before && self::state()['checked_at'] ) {
			return true;
		}
		update_option( self::OPTION, $config, false );
		self::apply();
		return true;
	}

	/**
	 * Checks sent field values against the fixed lists, before anything is saved.
	 *
	 * @param array $values Field => value.
	 * @return true|WP_Error
	 */
	public static function check_fields( array $values ) {
		$lists = array(
			'headers_hsts_age'    => self::HSTS_AGES,
			'headers_frame_value' => self::FRAME_VALUES,
			'headers_method'      => self::METHODS,
		);
		foreach ( $lists as $key => $allowed ) {
			if ( array_key_exists( $key, $values ) && ! in_array( (string) $values[ $key ], $allowed, true ) ) {
				return new WP_Error( 'lhc_headers_value', __( 'The value is not one of the choices.', 'lighthouse-connector' ) );
			}
		}
		return true;
	}

	/**
	 * Sets the headers up anew without a change of the settings, for the action button.
	 *
	 * @return array{ok:bool,message:string}
	 */
	public static function recheck() {
		$state = self::apply();
		$lines = array();
		foreach ( $state['notes'] as $note ) {
			$lines[] = self::note_text( $note );
		}
		return array(
			'ok'      => true,
			'message' => $lines ? implode( ' ', $lines ) : __( 'The headers were checked.', 'lighthouse-connector' ),
		);
	}

	/**
	 * Sends the headers assigned to PHP. A request of the own check that measures what arrives
	 * without them carries the current token and gets none.
	 */
	public static function send() {
		$state = self::state();
		if ( empty( $state['php'] ) || headers_sent() ) {
			return;
		}
		// phpcs:ignore WordPress.Security.NonceVerification.Recommended -- compared with a stored random token, nothing is changed.
		$token = isset( $_GET['lhc_hp'] ) ? sanitize_key( wp_unslash( $_GET['lhc_hp'] ) ) : '';
		if ( '' !== $token && hash_equals( (string) get_transient( self::PROBE ), $token ) ) {
			return;
		}
		$config = self::config();
		$wanted = self::wanted( $config );
		foreach ( $state['php'] as $key ) {
			if ( isset( $wanted[ $key ] ) ) {
				header( self::NAMES[ $key ] . ': ' . $wanted[ $key ] );
			}
		}
	}

	/**
	 * The result of the last setup or check.
	 *
	 * @return array{sources:array<string,string>,php:string[],notes:string[],checked_at:int,applied_at:int}
	 */
	public static function state() {
		$state = get_option( self::STATE, array() );
		$state = is_array( $state ) ? $state : array();
		return array(
			'sources'    => isset( $state['sources'] ) && is_array( $state['sources'] ) ? $state['sources'] : array(),
			'php'        => isset( $state['php'] ) && is_array( $state['php'] ) ? array_values( array_intersect( array_keys( self::NAMES ), $state['php'] ) ) : array(),
			'notes'      => isset( $state['notes'] ) && is_array( $state['notes'] ) ? array_values( array_map( 'strval', $state['notes'] ) ) : array(),
			'checked_at' => isset( $state['checked_at'] ) ? (int) $state['checked_at'] : 0,
			'applied_at' => isset( $state['applied_at'] ) ? (int) $state['applied_at'] : 0,
		);
	}

	/**
	 * The .htaccess in the root of the WordPress installation.
	 *
	 * @return string
	 */
	private static function htaccess() {
		if ( ! function_exists( 'get_home_path' ) ) {
			require_once ABSPATH . 'wp-admin/includes/file.php';
		}
		return trailingslashit( get_home_path() ) . '.htaccess';
	}

	/**
	 * Whether the web server reads .htaccess files at all (Apache, LiteSpeed).
	 *
	 * @return bool
	 */
	private static function server_reads_htaccess() {
		global $is_apache;
		return ! empty( $is_apache );
	}

	/**
	 * The content of the .htaccess outside the own block.
	 *
	 * @return string
	 */
	private static function foreign_rules() {
		$file = self::htaccess();
		if ( ! is_file( $file ) || ! is_readable( $file ) ) {
			return '';
		}
		$text = (string) file_get_contents( $file ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		return (string) preg_replace( '/# BEGIN ' . preg_quote( self::MARKER, '/' ) . '\R.*?# END ' . preg_quote( self::MARKER, '/' ) . '\R?/s', '', $text );
	}

	/**
	 * Headers that the .htaccess sets outside the own block.
	 *
	 * @return string[] Switches.
	 */
	private static function foreign_headers() {
		$rules = self::foreign_rules();
		$found = array();
		foreach ( self::NAMES as $key => $name ) {
			if ( preg_match( '/^\s*Header\s+(?:always\s+)?(?:set|add|append|merge|setifempty)\s+"?' . preg_quote( $name, '/' ) . '"?\s/im', $rules ) ) {
				$found[] = $key;
			}
		}
		return $found;
	}

	/**
	 * Whether the own block is in the .htaccess.
	 *
	 * @return bool
	 */
	public static function has_block() {
		$file = self::htaccess();
		if ( ! is_file( $file ) || ! is_readable( $file ) ) {
			return false;
		}
		return false !== strpos( (string) file_get_contents( $file ), '# BEGIN ' . self::MARKER ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
	}

	/**
	 * Lines of the own block for the given headers, built from the template.
	 *
	 * @param array<string,string> $headers Switch => value.
	 * @return string[]
	 */
	private static function block( array $headers ) {
		if ( ! $headers ) {
			return array();
		}
		$lines = array( '<IfModule mod_headers.c>' );
		foreach ( $headers as $key => $value ) {
			$lines[] = "\tHeader always set " . self::NAMES[ $key ] . ' "' . $value . '"';
		}
		$lines[] = '</IfModule>';
		return $lines;
	}

	/**
	 * Writes the own block, only through insert_with_markers(); the rest of the file stays.
	 *
	 * @param string[] $lines Lines; empty removes the block's content.
	 * @return bool
	 */
	private static function write_block( array $lines ) {
		if ( ! function_exists( 'insert_with_markers' ) ) {
			require_once ABSPATH . 'wp-admin/includes/misc.php';
		}
		return (bool) insert_with_markers( self::htaccess(), self::MARKER, $lines );
	}

	/**
	 * Takes the own block out of the .htaccess, markers included.
	 *
	 * @return bool Whether the file holds no block afterwards.
	 */
	public static function remove_block() {
		$file = self::htaccess();
		if ( ! self::has_block() ) {
			return true;
		}
		if ( ! is_writable( $file ) ) {
			return false;
		}
		$text = (string) file_get_contents( $file ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		// The block goes with the line break in front of it, so the file looks as before it was written.
		$rest = preg_replace( '/\R?# BEGIN ' . preg_quote( self::MARKER, '/' ) . '\R.*?# END ' . preg_quote( self::MARKER, '/' ) . '\R?/s', '', $text );
		if ( null === $rest ) {
			return false;
		}
		return false !== file_put_contents( $file, $rest ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- the file of the web server.
	}

	/**
	 * Keeps the current .htaccess, so a failing block can be undone at once.
	 */
	private static function backup() {
		$file = self::htaccess();
		$text = is_file( $file ) ? (string) file_get_contents( $file ) : null; // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		update_option(
			self::BACKUP,
			array(
				'at'     => time(),
				'exists' => null !== $text,
				'text'   => (string) $text,
			),
			false
		);
	}

	/**
	 * Puts the kept .htaccess back.
	 *
	 * @return bool
	 */
	private static function restore() {
		$backup = get_option( self::BACKUP, array() );
		if ( ! is_array( $backup ) || ! isset( $backup['exists'] ) ) {
			return false;
		}
		$file = self::htaccess();
		if ( ! $backup['exists'] ) {
			return ! is_file( $file ) || wp_delete_file( $file ) || ! is_file( $file );
		}
		return false !== file_put_contents( $file, (string) $backup['text'] ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- the file of the web server.
	}

	/**
	 * Asks for the own front page.
	 *
	 * @param bool $own    Whether PHP sends its headers (false: measure without them).
	 * @param bool $fresh  Whether to pass caches with an address of its own.
	 * @return array{ok:bool,status:int,headers:array<string,string>}
	 */
	private static function probe( $own, $fresh = true ) {
		$args = array();
		if ( ! $own ) {
			$args['lhc_hp'] = (string) get_transient( self::PROBE );
		}
		if ( $fresh ) {
			$args['lhc_fresh'] = wp_rand( 100000, 999999 );
		}
		$response = wp_remote_get(
			$args ? add_query_arg( $args, home_url( '/' ) ) : home_url( '/' ),
			array(
				'timeout'             => self::PROBE_TIMEOUT,
				'redirection'         => 3,
				'limit_response_size' => 65536,
				/** This filter is documented in wp-includes/class-wp-http-streams.php */
				'sslverify'           => (bool) apply_filters( 'https_local_ssl_verify', false ),
				'user-agent'          => 'Lighthouse Connector/' . LHC_VERSION . ' (self check)',
			)
		);
		if ( is_wp_error( $response ) ) {
			return array(
				'ok'      => false,
				'status'  => 0,
				'headers' => array(),
			);
		}
		$status  = (int) wp_remote_retrieve_response_code( $response );
		$headers = array();
		foreach ( self::NAMES as $key => $name ) {
			$value = wp_remote_retrieve_header( $response, $name );
			$value = is_array( $value ) ? implode( ', ', $value ) : (string) $value;
			if ( '' !== trim( $value ) && ( 'nosniff' !== $key || false !== stripos( $value, 'nosniff' ) ) ) {
				$headers[ $key ] = trim( $value );
			}
		}
		return array(
			'ok'      => $status > 0 && $status < 500,
			'status'  => $status,
			'headers' => $headers,
		);
	}

	/**
	 * Sets the headers up anew: measures what already arrives, writes the own block where the
	 * method allows it and checks its effect, gives the rest to PHP and checks again.
	 *
	 * @return array The new state.
	 */
	public static function apply() {
		if ( get_transient( self::LOCK ) ) {
			return self::state();
		}
		set_transient( self::LOCK, 1, 2 * MINUTE_IN_SECONDS );
		try {
			return self::run_apply();
		} finally {
			delete_transient( self::LOCK );
		}
	}

	/**
	 * The steps of apply().
	 *
	 * @return array
	 */
	private static function run_apply() {
		$config  = self::config();
		$wanted  = self::wanted( $config );
		$notes   = array();
		$sources = array();
		$method  = $config['method'];
		set_transient( self::PROBE, strtolower( wp_generate_password( 20, false, false ) ), 5 * MINUTE_IN_SECONDS );
		if ( $config['on']['hsts'] && ! self::https() ) {
			$notes[] = 'not_https';
		}
		$previous = self::state();

		// What arrives without anything of the connector: the own block goes out first.
		$had_block = self::has_block();
		if ( $had_block ) {
			self::backup();
			if ( ! self::remove_block() ) {
				$notes[] = 'htaccess_not_writable';
			}
		}
		$plain = self::probe( false );
		if ( ! $plain['ok'] ) {
			if ( $had_block ) {
				self::restore();
			}
			$previous['notes']      = array_values( array_unique( array_merge( $notes, array( 0 === $plain['status'] ? 'loopback_failed' : 'site_error' ) ) ) );
			$previous['checked_at'] = time();
			update_option( self::STATE, $previous, true );
			return $previous;
		}
		$needed = array();
		foreach ( $wanted as $key => $value ) {
			if ( isset( $plain['headers'][ $key ] ) ) {
				$sources[ $key ] = 'upstream';
			} else {
				$needed[ $key ] = $value;
			}
		}

		// Headers the .htaccess sets elsewhere but that do not arrive: not written twice.
		$foreign = array_intersect( self::foreign_headers(), array_keys( $needed ) );
		foreach ( $foreign as $key ) {
			$notes[] = 'foreign:' . $key;
		}
		$for_file = array_diff_key( $needed, array_flip( $foreign ) );

		$by_file = array();
		if ( $for_file && in_array( $method, array( 'auto', 'htaccess' ), true ) ) {
			$file = self::htaccess();
			if ( ! self::server_reads_htaccess() ) {
				$notes[] = 'not_apache';
			} elseif ( ( is_file( $file ) && ! is_writable( $file ) ) || ( ! is_file( $file ) && ! is_writable( dirname( $file ) ) ) ) {
				$notes[] = 'htaccess_not_writable';
			} else {
				self::backup();
				if ( ! self::write_block( self::block( $for_file ) ) ) {
					$notes[] = 'htaccess_not_writable';
				} else {
					$after = self::probe( false );
					if ( ! $after['ok'] ) {
						// The block breaks the site: the backup goes back at once.
						self::restore();
						$notes[] = 'htaccess_error';
					} else {
						foreach ( $for_file as $key => $value ) {
							if ( isset( $after['headers'][ $key ] ) ) {
								$by_file[ $key ] = $value;
								$sources[ $key ] = 'htaccess';
							}
						}
						if ( ! $by_file ) {
							self::remove_block();
							$notes[] = 'htaccess_ineffective';
						} elseif ( count( $by_file ) < count( $for_file ) ) {
							self::write_block( self::block( $by_file ) );
						}
					}
				}
			}
		}

		$php = array();
		if ( in_array( $method, array( 'auto', 'php' ), true ) ) {
			foreach ( $needed as $key => $value ) {
				if ( ! isset( $sources[ $key ] ) ) {
					$php[] = $key;
				}
			}
		}
		$state = array(
			'sources'    => $sources,
			'php'        => $php,
			'notes'      => array(),
			'checked_at' => time(),
			'applied_at' => time(),
		);
		update_option( self::STATE, $state, true );
		if ( $php ) {
			$own = self::probe( true );
			$hit = self::probe( true, false );
			foreach ( $php as $key ) {
				if ( isset( $own['headers'][ $key ] ) ) {
					$sources[ $key ] = 'php';
					if ( $hit['ok'] && ! isset( $hit['headers'][ $key ] ) ) {
						$notes[] = 'php_cached:' . $key;
					}
				} else {
					$notes[] = 'php_missing:' . $key;
				}
			}
		}
		foreach ( self::NAMES as $key => $name ) {
			if ( empty( $config['on'][ $key ] ) ) {
				$sources[ $key ] = 'off';
			} elseif ( ! isset( $sources[ $key ] ) ) {
				$sources[ $key ] = 'missing';
			}
		}
		$state['sources'] = $sources;
		$state['notes']   = array_values( array_unique( $notes ) );
		update_option( self::STATE, $state, true );
		set_transient( self::CHECKED, 1, 6 * HOUR_IN_SECONDS );
		return $state;
	}

	/**
	 * Looks again, at most every six hours, whether the headers arrive at a visitor; a header
	 * that stopped arriving is reported, nothing is rewritten.
	 */
	public static function verify() {
		$config = self::config();
		if ( ! in_array( true, $config['on'], true ) || get_transient( self::CHECKED ) || get_transient( self::LOCK ) ) {
			return;
		}
		set_transient( self::CHECKED, 1, 6 * HOUR_IN_SECONDS );
		$state = self::state();
		$seen  = self::probe( true, false );
		if ( ! $seen['ok'] ) {
			return;
		}
		$notes = array_values(
			array_filter(
				$state['notes'],
				function ( $note ) {
					return 0 !== strpos( $note, 'lost:' );
				}
			)
		);
		foreach ( $state['sources'] as $key => $source ) {
			if ( in_array( $source, array( 'upstream', 'htaccess', 'php' ), true ) && ! isset( $seen['headers'][ $key ] ) ) {
				$notes[] = 'lost:' . $key;
			}
		}
		$state['notes']      = $notes;
		$state['checked_at'] = time();
		update_option( self::STATE, $state, true );
	}

	/**
	 * What the inventory tells Lighthouse.
	 *
	 * @return array
	 */
	public static function report() {
		$config = self::config();
		$state  = self::state();
		return array(
			'on'              => $config['on'],
			'hsts_age'        => $config['hsts_age'],
			'hsts_subdomains' => $config['hsts_subdomains'],
			'frame_value'     => $config['frame_value'],
			'method'          => $config['method'],
			'sources'         => (object) $state['sources'],
			'notes'           => $state['notes'],
			'checked_at'      => $state['checked_at'],
			'block'           => self::has_block(),
		);
	}

	/**
	 * Names of the sources for the status line.
	 *
	 * @return array<string,string>
	 */
	public static function source_labels() {
		return array(
			'upstream' => __( 'In front of the site', 'lighthouse-connector' ),
			'htaccess' => '.htaccess',
			'php'      => 'PHP',
			'missing'  => __( 'missing', 'lighthouse-connector' ),
			'off'      => __( 'off', 'lighthouse-connector' ),
		);
	}

	/**
	 * A note as a sentence.
	 *
	 * @param string $note Note code.
	 * @return string
	 */
	public static function note_text( $note ) {
		$parts = explode( ':', $note, 2 );
		$name  = isset( $parts[1], self::NAMES[ $parts[1] ] ) ? self::NAMES[ $parts[1] ] : '';
		switch ( $parts[0] ) {
			case 'not_https':
				return __( 'HSTS is only sent over HTTPS.', 'lighthouse-connector' );
			case 'loopback_failed':
				return __( 'The site cannot reach its own front page; nothing was changed.', 'lighthouse-connector' );
			case 'site_error':
				return __( 'The front page answers with an error; nothing was changed.', 'lighthouse-connector' );
			case 'not_apache':
				return __( 'The web server does not read .htaccess files.', 'lighthouse-connector' );
			case 'htaccess_not_writable':
				return __( 'The .htaccess cannot be written.', 'lighthouse-connector' );
			case 'htaccess_error':
				return __( 'With the block the site answered with an error; the backup of the .htaccess was put back.', 'lighthouse-connector' );
			case 'htaccess_ineffective':
				return __( 'The block in the .htaccess had no effect and was taken out again.', 'lighthouse-connector' );
			/* translators: %s: header name */
			case 'foreign':
				return sprintf( __( '%s is set elsewhere in the .htaccess but does not arrive.', 'lighthouse-connector' ), $name );
			/* translators: %s: header name */
			case 'php_missing':
				return sprintf( __( '%s sent by PHP does not arrive; something in front of the site removes it.', 'lighthouse-connector' ), $name );
			/* translators: %s: header name */
			case 'php_cached':
				return sprintf( __( '%s sent by PHP is missing on cached pages.', 'lighthouse-connector' ), $name );
			/* translators: %s: header name */
			case 'lost':
				return sprintf( __( '%s no longer arrives.', 'lighthouse-connector' ), $name );
		}
		return $note;
	}

	/**
	 * The state in one line per header, with the notes after it.
	 *
	 * @return string
	 */
	public static function status_text() {
		$state  = self::state();
		$labels = self::source_labels();
		if ( ! $state['checked_at'] ) {
			return __( 'Not set up yet.', 'lighthouse-connector' );
		}
		$lines = array();
		foreach ( self::NAMES as $key => $name ) {
			$source  = isset( $state['sources'][ $key ] ) ? $state['sources'][ $key ] : 'off';
			$lines[] = $name . ': ' . ( isset( $labels[ $source ] ) ? $labels[ $source ] : $source );
		}
		foreach ( $state['notes'] as $note ) {
			$lines[] = self::note_text( $note );
		}
		return implode( "\n", $lines );
	}

	/**
	 * The settings fields, for Lighthouse and for the page in WordPress.
	 *
	 * @param string $section Section key.
	 * @return array[]
	 */
	public static function fields( $section ) {
		return array(
			array(
				'key'     => 'headers_hsts',
				'label'   => 'Strict-Transport-Security (HSTS)',
				'type'    => 'bool',
				'section' => $section,
				'help'    => __( 'Browsers then reach the site only over HTTPS. Only for sites that are served over HTTPS for good.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'headers_hsts_age',
				'label'   => __( 'HSTS duration', 'lighthouse-connector' ),
				'type'    => 'select',
				'section' => $section,
				'options' => self::age_options(),
				'show_if' => array(
					'field' => 'headers_hsts',
					'is'    => true,
				),
			),
			array(
				'key'     => 'headers_hsts_subdomains',
				'label'   => __( 'Include subdomains', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => $section,
				'help'    => __( 'Only if every subdomain is served over HTTPS.', 'lighthouse-connector' ),
				'show_if' => array(
					'field' => 'headers_hsts',
					'is'    => true,
				),
			),
			array(
				'key'     => 'headers_nosniff',
				'label'   => 'X-Content-Type-Options: nosniff',
				'type'    => 'bool',
				'section' => $section,
				'help'    => __( 'Browsers keep to the declared file type and do not guess one themselves, so an uploaded file is not run as a script.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'headers_frame',
				'label'   => 'X-Frame-Options',
				'type'    => 'bool',
				'section' => $section,
				'help'    => __( 'Other sites may no longer show the site in a frame.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'headers_frame_value',
				'label'   => __( 'Frames allowed', 'lighthouse-connector' ),
				'type'    => 'select',
				'section' => $section,
				'options' => array(
					'SAMEORIGIN' => __( 'Only by the site itself (SAMEORIGIN)', 'lighthouse-connector' ),
					'DENY'       => __( 'Never (DENY)', 'lighthouse-connector' ),
				),
				'show_if' => array(
					'field' => 'headers_frame',
					'is'    => true,
				),
			),
			array(
				'key'     => 'headers_referrer',
				'label'   => 'Referrer-Policy: strict-origin-when-cross-origin',
				'type'    => 'bool',
				'section' => $section,
				'help'    => __( 'Other sites reached through a link learn only the domain, not the full address with path and parameters.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'headers_permissions',
				'label'   => 'Permissions-Policy',
				'type'    => 'bool',
				'section' => $section,
				'help'    => __( 'Switches off camera, microphone, location, payment and USB for the site and everything it embeds. Not with maps that show the own location or with payment buttons.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'headers_method',
				'label'   => __( 'Method', 'lighthouse-connector' ),
				'type'    => 'select',
				'section' => $section,
				'options' => self::method_options(),
			),
			array(
				'key'     => 'headers_status',
				'label'   => __( 'State', 'lighthouse-connector' ),
				'type'    => 'info',
				'section' => $section,
			),
			array(
				'key'     => 'headers_recheck',
				'label'   => __( 'Check again', 'lighthouse-connector' ),
				'type'    => 'action',
				'section' => $section,
				'button'  => __( 'Check again', 'lighthouse-connector' ),
				'run'     => array( __CLASS__, 'recheck' ),
			),
		);
	}

	/**
	 * Choices of the HSTS duration.
	 *
	 * @return array<string,string>
	 */
	public static function age_options() {
		return array(
			'86400'    => __( '1 day', 'lighthouse-connector' ),
			'15552000' => __( '6 months', 'lighthouse-connector' ),
			'31536000' => __( '1 year', 'lighthouse-connector' ),
		);
	}

	/**
	 * Choices of the method.
	 *
	 * @return array<string,string>
	 */
	public static function method_options() {
		return array(
			'auto'     => __( 'Automatic', 'lighthouse-connector' ),
			'htaccess' => '.htaccess',
			'php'      => 'PHP',
		);
	}

	/**
	 * The values of the fields.
	 *
	 * @return array
	 */
	public static function values() {
		$config = self::config();
		$values = array();
		foreach ( array_keys( self::NAMES ) as $key ) {
			$values[ 'headers_' . $key ] = $config['on'][ $key ];
		}
		return $values + array(
			'headers_hsts_age'        => $config['hsts_age'],
			'headers_hsts_subdomains' => $config['hsts_subdomains'],
			'headers_frame_value'     => $config['frame_value'],
			'headers_method'          => $config['method'],
			'headers_status'          => self::status_text(),
		);
	}

	/**
	 * Takes the values of the fields that were sent.
	 *
	 * @param array $values Field => value.
	 * @return true|WP_Error|null Null when no field of the headers was sent.
	 */
	public static function save_fields( array $values ) {
		$changes = array();
		foreach ( array_keys( self::NAMES ) as $key ) {
			if ( array_key_exists( 'headers_' . $key, $values ) ) {
				$changes[ $key ] = (bool) $values[ 'headers_' . $key ];
			}
		}
		foreach ( array( 'hsts_age', 'hsts_subdomains', 'frame_value', 'method' ) as $key ) {
			if ( array_key_exists( 'headers_' . $key, $values ) ) {
				$changes[ $key ] = 'hsts_subdomains' === $key ? (bool) $values[ 'headers_' . $key ] : (string) $values[ 'headers_' . $key ];
			}
		}
		return $changes ? self::set( $changes ) : null;
	}
}
