<?php
/**
 * Recovery key: lifts the settings lock and the protection against deactivation on the site
 * when the primary instance can no longer be reached. Lighthouse creates the key and keeps it;
 * the site only stores a hash of it.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Stores the hash of the recovery key and checks keys entered on the site.
 */
class LHC_Recovery {

	/**
	 * Option with hash, fingerprint and use of the key.
	 */
	const OPTION = 'lhc_recovery';

	/**
	 * Failed entries allowed per window, for the whole site.
	 */
	const MAX_FAILURES = 5;

	/**
	 * Length of the window for failed entries, in seconds.
	 */
	const FAILURE_WINDOW = 900;

	/**
	 * Transient that counts failed entries.
	 */
	const FAILURES = 'lhc_recovery_failures';

	/**
	 * Stored state: hash, fp, set_at, used_at, used_by.
	 *
	 * @return array
	 */
	public static function state() {
		$state = get_option( self::OPTION, array() );
		return array_merge(
			array(
				'hash'    => '',
				'fp'      => '',
				'set_at'  => 0,
				'used_at' => 0,
				'used_by' => '',
			),
			is_array( $state ) ? $state : array()
		);
	}

	/**
	 * Whether a key is stored.
	 *
	 * @return bool
	 */
	public static function is_set() {
		return '' !== self::state()['hash'];
	}

	/**
	 * Characters of a key as compared: upper case Base32, without grouping.
	 *
	 * @param string $key Key as entered.
	 * @return string
	 */
	public static function normalize( $key ) {
		return (string) preg_replace( '/[^A-Z2-7]/', '', strtoupper( (string) $key ) );
	}

	/**
	 * Hash of a normalized key, as Lighthouse computes it.
	 *
	 * @param string $normalized Normalized key.
	 * @return string
	 */
	public static function hash( $normalized ) {
		return hash( 'sha256', 'lhc-recovery|' . $normalized );
	}

	/**
	 * Stores the hash of a new key sent by the primary instance. The use of the former key is
	 * forgotten with it.
	 *
	 * @param array $args Arguments: hash (64 hex digits), fp (fingerprint, 12 hex digits).
	 * @return array|WP_Error
	 */
	public static function set( array $args ) {
		$hash = isset( $args['hash'] ) ? strtolower( (string) $args['hash'] ) : '';
		$fp   = isset( $args['fp'] ) ? strtolower( (string) $args['fp'] ) : '';
		if ( ! preg_match( '/^[0-9a-f]{64}$/', $hash ) || ! preg_match( '/^[0-9a-f]{12}$/', $fp ) ) {
			return new WP_Error( 'lhc_args', __( 'The recovery key is invalid.', 'lighthouse-connector' ) );
		}
		if ( hash_equals( self::state()['hash'], $hash ) ) {
			// The same key again: nothing changes, its use stays noted.
			return array( 'message' => __( 'Recovery key stored.', 'lighthouse-connector' ) );
		}
		update_option(
			self::OPTION,
			array(
				'hash'    => $hash,
				'fp'      => $fp,
				'set_at'  => time(),
				'used_at' => 0,
				'used_by' => '',
			),
			false
		);
		return array( 'message' => __( 'Recovery key stored.', 'lighthouse-connector' ) );
	}

	/**
	 * What the inventory reports about the key; never the hash itself.
	 *
	 * @return array|null
	 */
	public static function report() {
		$state = self::state();
		if ( '' === $state['hash'] ) {
			return null;
		}
		return array(
			'fp'      => $state['fp'],
			'set_at'  => (int) $state['set_at'],
			'used_at' => (int) $state['used_at'],
			'used_by' => (string) $state['used_by'],
		);
	}

	/**
	 * Whether entering a key would change anything: the settings are locked or the connector
	 * is protected against deactivation.
	 *
	 * @return bool
	 */
	public static function needed() {
		return LHC_State::settings_locked() || LHC_Guard::is_protected();
	}

	/**
	 * Checks an entered key. A correct key lifts the settings lock and the protection against
	 * deactivation for good; the primary instance learns this with the next report and only
	 * locks again when told so there.
	 *
	 * @param string $key   Key as entered.
	 * @param string $actor Login of the user who entered it.
	 * @return true|WP_Error
	 */
	public static function unlock( $key, $actor ) {
		$state = self::state();
		if ( '' === $state['hash'] ) {
			return new WP_Error( 'lhc_recovery', __( 'No recovery key is stored on this site.', 'lighthouse-connector' ) );
		}
		$failures = (int) get_transient( self::FAILURES );
		if ( $failures >= self::MAX_FAILURES ) {
			return new WP_Error( 'lhc_recovery', __( 'Too many wrong entries. Please try again in 15 minutes.', 'lighthouse-connector' ) );
		}
		$normalized = self::normalize( $key );
		if ( '' === $normalized || ! hash_equals( $state['hash'], self::hash( $normalized ) ) ) {
			set_transient( self::FAILURES, $failures + 1, self::FAILURE_WINDOW );
			self::log( $actor, false, __( 'Wrong recovery key entered', 'lighthouse-connector' ) );
			return new WP_Error( 'lhc_recovery', __( 'The recovery key is not correct.', 'lighthouse-connector' ) );
		}
		delete_transient( self::FAILURES );
		LHC_State::set_g(
			array(
				'settings_locked' => false,
				'protected'       => false,
				'unlocked_until'  => 0,
			)
		);
		$state['used_at'] = time();
		$state['used_by'] = (string) $actor;
		update_option( self::OPTION, $state, false );
		self::log( $actor, true, __( 'Unlocked with the recovery key: settings lock and protection against deactivation lifted', 'lighthouse-connector' ) );
		return true;
	}

	/**
	 * Writes to the log of the primary instance, which the key belongs to.
	 *
	 * @param string $actor   Login.
	 * @param bool   $ok      Result.
	 * @param string $message Message.
	 */
	private static function log( $actor, $ok, $message ) {
		$primary = LHC_State::primary();
		$before  = $primary ? LHC_State::use_slot( $primary ) : null;
		try {
			LHC_State::log( 'recovery', $actor, $ok, $message );
		} finally {
			if ( $primary ) {
				LHC_State::use_slot( $before );
			}
		}
	}
}
