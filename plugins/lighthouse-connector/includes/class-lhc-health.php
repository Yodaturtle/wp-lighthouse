<?php
/**
 * Site Health for Lighthouse: the checks of WordPress run in the background once a day, and
 * their results go into the report.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Runs the checks of Site Health and keeps their results.
 */
class LHC_Health {

	const OPTION = 'lhc_health';
	const HOOK   = 'lhc_health_check';

	/**
	 * Results older than this are renewed.
	 */
	const MAX_AGE = DAY_IN_SECONDS;

	/**
	 * How many results are kept, and how long the checks of one run may take together.
	 */
	const MAX_TESTS   = 60;
	const MAX_SECONDS = 20;

	/**
	 * Registers the background run.
	 */
	public static function init() {
		add_action( self::HOOK, array( __CLASS__, 'run' ) );
	}

	/**
	 * The results for the report. Asks for a fresh run when they are missing or old.
	 *
	 * @return array at (0 before the first run) and tests.
	 */
	public static function for_report() {
		$state = get_option( self::OPTION, array() );
		$state = is_array( $state ) ? $state : array();
		$at    = isset( $state['at'] ) ? (int) $state['at'] : 0;
		if ( time() - $at > self::MAX_AGE && ! wp_next_scheduled( self::HOOK ) ) {
			wp_schedule_single_event( time() + 30, self::HOOK );
		}
		return array(
			'at'    => $at,
			'tests' => isset( $state['tests'] ) && is_array( $state['tests'] ) ? array_values( $state['tests'] ) : array(),
		);
	}

	/**
	 * Runs the checks WordPress lists for Site Health and keeps what they found: those that run
	 * directly, and those meant for the browser that can also be called directly.
	 */
	public static function run() {
		if ( ! LHC_State::any_paired() || lhc_is_disabled() ) {
			return;
		}
		// The checks live in the backend of WordPress, which a background run does not load.
		require_once ABSPATH . 'wp-admin/includes/admin.php';
		if ( ! class_exists( 'WP_Site_Health' ) ) {
			require_once ABSPATH . 'wp-admin/includes/class-wp-site-health.php';
		}
		$health = WP_Site_Health::get_instance();
		$tests  = WP_Site_Health::get_tests();
		$start  = microtime( true );
		$out    = array();
		$calls  = array();
		foreach ( isset( $tests['direct'] ) && is_array( $tests['direct'] ) ? $tests['direct'] : array() as $id => $test ) {
			if ( empty( $test['test'] ) ) {
				continue;
			}
			if ( is_string( $test['test'] ) && is_callable( array( $health, 'get_test_' . $test['test'] ) ) ) {
				$calls[ $id ] = array( $health, 'get_test_' . $test['test'] );
			} elseif ( is_callable( $test['test'] ) ) {
				$calls[ $id ] = $test['test'];
			}
		}
		foreach ( isset( $tests['async'] ) && is_array( $tests['async'] ) ? $tests['async'] : array() as $id => $test ) {
			if ( ! empty( $test['async_direct_test'] ) && is_callable( $test['async_direct_test'] ) ) {
				$calls[ $id ] = $test['async_direct_test'];
			}
		}
		foreach ( $calls as $id => $call ) {
			if ( count( $out ) >= self::MAX_TESTS || microtime( true ) - $start > self::MAX_SECONDS ) {
				break;
			}
			try {
				$result = call_user_func( $call );
			} catch ( Throwable $e ) {
				continue;
			}
			if ( ! is_array( $result ) || empty( $result['label'] ) || empty( $result['status'] ) ) {
				continue;
			}
			/** This filter is documented in wp-admin/includes/class-wp-site-health.php */
			$result = apply_filters( 'site_status_test_result', $result ); // phpcs:ignore WordPress.NamingConventions.PrefixAllGlobals.NonPrefixedHooknameFound -- hook of WordPress.
			if ( ! is_array( $result ) || ! in_array( $result['status'], array( 'good', 'recommended', 'critical' ), true ) ) {
				continue;
			}
			$out[] = array(
				'id'     => substr( sanitize_key( (string) $id ), 0, 60 ),
				'label'  => self::text( $result['label'], 200 ),
				'status' => $result['status'],
				'badge'  => isset( $result['badge']['label'] ) ? self::text( $result['badge']['label'], 40 ) : '',
				'text'   => isset( $result['description'] ) ? self::text( $result['description'], 600 ) : '',
			);
		}
		update_option(
			self::OPTION,
			array(
				'at'    => time(),
				'tests' => $out,
			),
			false
		);
		LHC_Heartbeat::soon();
	}

	/**
	 * Plain text of bounded length.
	 *
	 * @param mixed $value  Text, possibly with markup.
	 * @param int   $length Longest result.
	 * @return string
	 */
	private static function text( $value, $length ) {
		// Markup becomes a space first, so sentences of neighbouring paragraphs do not run together.
		$text = is_scalar( $value ) ? trim( preg_replace( '/\s+/', ' ', wp_strip_all_tags( html_entity_decode( preg_replace( '/<[^>]+>/', ' $0', (string) $value ), ENT_QUOTES, 'UTF-8' ) ) ) ) : '';
		return mb_substr( $text, 0, $length );
	}
}
