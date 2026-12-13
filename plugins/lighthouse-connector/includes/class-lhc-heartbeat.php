<?php
/**
 * Reports initiated by this site.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Sends a signed inventory report to Lighthouse twice a day and shortly after
 * plugins or themes change locally, so the central view stays accurate even
 * when nobody triggers a refresh there.
 */
class LHC_Heartbeat {

	const HOOK = 'lhc_heartbeat';

	const ACTIVITY_HOOK = 'lhc_activity_ping';

	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_action( self::HOOK, array( __CLASS__, 'send_all' ) );
		add_action( self::ACTIVITY_HOOK, array( __CLASS__, 'activity_all' ) );
		foreach ( array( 'upgrader_process_complete', 'activated_plugin', 'deactivated_plugin', 'deleted_plugin', 'switch_theme' ) as $hook ) {
			add_action( $hook, array( __CLASS__, 'soon' ), 99, 0 );
		}
	}

	/**
	 * Schedules the recurring report.
	 */
	public static function schedule() {
		if ( ! wp_next_scheduled( self::HOOK ) ) {
			wp_schedule_event( time() + 10 * MINUTE_IN_SECONDS, 'twicedaily', self::HOOK );
		}
	}

	/**
	 * Removes all scheduled reports.
	 */
	public static function unschedule() {
		wp_clear_scheduled_hook( self::HOOK );
	}

	/**
	 * Schedules one extra report after a local change. Changes made by a Lighthouse
	 * command already return a report and need no extra one.
	 */
	public static function soon() {
		if ( ! LHC_State::any_paired() || lhc_is_disabled() || ( defined( 'REST_REQUEST' ) && REST_REQUEST ) ) {
			return;
		}
		$next = wp_next_scheduled( self::HOOK );
		if ( ! $next || $next > time() + 2 * MINUTE_IN_SECONDS ) {
			wp_schedule_single_event( time() + 30, self::HOOK );
		}
	}

	/**
	 * Schedules a short message after new activity, so Lighthouse fetches the entries soon; also
	 * after changes made through the REST API of WordPress, which the block editor uses.
	 */
	public static function activity_soon() {
		if ( LHC_Rest::running() || wp_next_scheduled( self::ACTIVITY_HOOK ) ) {
			return;
		}
		wp_schedule_single_event( time() + 20, self::ACTIVITY_HOOK );
	}

	/**
	 * Scheduled run: every connection with the capability "activity" learns where the log stands.
	 */
	public static function activity_all() {
		foreach ( LHC_State::paired_slots( true ) as $slot ) {
			LHC_State::in_slot( $slot, array( __CLASS__, 'activity' ) );
		}
	}

	/**
	 * Tells the instance of the connection in use where the activity log stands. The message
	 * carries no entries; Lighthouse fetches them with a signed command. Best effort.
	 */
	public static function activity() {
		if ( ! LHC_State::is_paired() || lhc_is_disabled() || ! LHC_State::is_approved() || ! LHC_State::has_cap( 'activity' ) ) {
			return;
		}
		$state = LHC_Activity::report();
		if ( ! $state ) {
			return;
		}
		$body = wp_json_encode(
			array(
				'v'     => LHC_PROTOCOL,
				'site'  => (string) LHC_State::value( 'site_id' ),
				'type'  => 'activity',
				'iat'   => time(),
				'nonce' => LHC_Crypto::token( 16 ),
				'data'  => array( 'head' => (int) $state['head'] ),
			)
		);
		wp_remote_post(
			untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/heartbeat',
			array(
				'timeout'  => 5,
				'blocking' => false,
				'headers'  => array(
					'Content-Type'      => 'application/json',
					LHC_Rest::SIGNATURE => LHC_Crypto::sign( $body ),
				),
				'body'     => $body,
			)
		);
	}

	/**
	 * Tells the instance of the connection in use that the site ends the connection, so it does
	 * not have to find out by failing calls. Best effort: nothing depends on the answer.
	 *
	 * @param string $reason Either "unpaired" (ended on the site) or "removed" (the connector goes).
	 */
	public static function goodbye( $reason ) {
		if ( ! LHC_State::is_paired() || lhc_is_disabled() ) {
			return;
		}
		$body = wp_json_encode(
			array(
				'v'     => LHC_PROTOCOL,
				'site'  => (string) LHC_State::value( 'site_id' ),
				'type'  => 'goodbye',
				'iat'   => time(),
				'nonce' => LHC_Crypto::token( 16 ),
				'data'  => array( 'reason' => 'removed' === $reason ? 'removed' : 'unpaired' ),
			)
		);
		wp_remote_post(
			untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/heartbeat',
			array(
				'timeout' => 8,
				'headers' => array(
					'Content-Type'      => 'application/json',
					LHC_Rest::SIGNATURE => LHC_Crypto::sign( $body ),
				),
				'body'    => $body,
			)
		);
	}

	/**
	 * Scheduled run: every connection reports to its instance.
	 */
	public static function send_all() {
		LHC_State::prune_logs();
		LHC_Embed::prune_log();
		foreach ( LHC_State::paired_slots( true ) as $slot ) {
			LHC_State::in_slot( $slot, array( __CLASS__, 'send' ) );
		}
	}

	/**
	 * Sends a signed report to Lighthouse.
	 *
	 * @return true|WP_Error
	 */
	public static function send() {
		if ( ! LHC_State::is_paired() || lhc_is_disabled() ) {
			return new WP_Error( 'lhc_unpaired', __( 'The site is not paired.', 'lighthouse-connector' ) );
		}
		if ( ! LHC_State::is_approved() ) {
			return new WP_Error( 'lhc_pending', __( 'The primary instance has not approved this connection yet.', 'lighthouse-connector' ) );
		}
		// The regular report is also the moment for the daily file check.
		LHC_Security::scan_if_due();
		LHC_Headers::verify();
		$body     = wp_json_encode(
			array(
				'v'     => LHC_PROTOCOL,
				'site'  => (string) LHC_State::value( 'site_id' ),
				'type'  => 'report',
				'iat'   => time(),
				'nonce' => LHC_Crypto::token( 16 ),
				'data'  => LHC_Inventory::report( true ),
			)
		);
		$response = wp_remote_post(
			untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/heartbeat',
			array(
				'timeout' => 30,
				'headers' => array(
					'Content-Type'      => 'application/json',
					LHC_Rest::SIGNATURE => LHC_Crypto::sign( $body ),
				),
				'body'    => $body,
			)
		);
		if ( is_wp_error( $response ) ) {
			return new WP_Error( 'lhc_unreachable', __( 'Lighthouse is not reachable.', 'lighthouse-connector' ) );
		}
		$raw = (string) wp_remote_retrieve_body( $response );
		if ( 200 !== (int) wp_remote_retrieve_response_code( $response )
			|| ! LHC_Crypto::verify( $raw, (string) wp_remote_retrieve_header( $response, LHC_Rest::SIGNATURE ), (string) LHC_State::value( 'instance_key' ) ) ) {
			return new WP_Error( 'lhc_rejected', __( 'Lighthouse did not accept the report.', 'lighthouse-connector' ) );
		}
		LHC_State::update( array( 'last_contact' => time() ) );
		$answer = json_decode( $raw, true );
		if ( is_array( $answer ) && isset( $answer['mode'] ) && in_array( $answer['mode'], array( 'push', 'pull' ), true ) ) {
			LHC_Pull::set_mode( $answer['mode'] );
		}
		if ( is_array( $answer ) && isset( $answer['recovery'] ) && is_array( $answer['recovery'] ) && LHC_State::is_primary() ) {
			LHC_Recovery::set( $answer['recovery'] );
		}
		if ( is_array( $answer ) && isset( $answer['catalog'] ) ) {
			LHC_Updates::stamp_seen( (string) $answer['catalog'] );
		}
		// Results that could not be delivered earlier go out now; leftover queue entries run.
		LHC_Pull::flush_outbox();
		if ( LHC_Queue::entries() ) {
			LHC_Queue::run();
		}
		return true;
	}
}
