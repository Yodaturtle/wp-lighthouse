<?php
/**
 * What every request of the site needs from the connector, loaded together with the options of
 * WordPress: a visitor's request asks the database nothing for the connector. The record holds
 * no key and no secret.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Start record of the connector.
 */
class LHC_Boot {

	const OPTION = 'lhc_boot';

	/**
	 * Options read with every request. They exist from the first run of a version on and load
	 * with WordPress; an option that is missing would cost a query each time it is asked for.
	 */
	const EVERY_REQUEST = array( 'lhc_trusted_proxies', 'lhc_harden', 'lhc_features', 'lhc_headers_state' );

	/**
	 * The record as read in this request.
	 *
	 * @var array|null
	 */
	private static $data = null;

	/**
	 * Returns the record. The first request of a version writes it anew.
	 *
	 * @return array{v:string,pull:bool}
	 */
	public static function get() {
		if ( null === self::$data ) {
			$stored = get_option( self::OPTION, null );
			if ( ! is_array( $stored ) || ! isset( $stored['v'] ) || LHC_VERSION !== $stored['v'] ) {
				$stored = self::refresh();
			}
			self::$data = $stored;
		}
		return self::$data;
	}

	/**
	 * Whether a connected instance waits for this site to ask for work.
	 *
	 * @return bool
	 */
	public static function pull() {
		$data = self::get();
		return ! empty( $data['pull'] );
	}

	/**
	 * Writes the record from the state of the connections and makes sure the options every
	 * request reads load with WordPress.
	 *
	 * @return array{v:string,pull:bool}
	 */
	public static function refresh() {
		foreach ( self::EVERY_REQUEST as $name ) {
			self::load_with_wordpress( $name );
		}
		$data = array(
			'v'    => LHC_VERSION,
			'pull' => LHC_Pull::any_active(),
		);
		if ( get_option( self::OPTION, null ) !== $data ) {
			update_option( self::OPTION, $data, true );
		}
		self::$data = $data;
		return $data;
	}

	/**
	 * Follows a change of the connections: the record is written again when it no longer fits.
	 */
	public static function sync() {
		$stored = get_option( self::OPTION, null );
		if ( ! is_array( $stored ) || ! isset( $stored['v'] ) || LHC_VERSION !== $stored['v'] || ! empty( $stored['pull'] ) !== LHC_Pull::any_active() ) {
			self::refresh();
		}
	}

	/**
	 * Makes an option exist and load with the options of WordPress.
	 *
	 * @param string $name Option name.
	 */
	private static function load_with_wordpress( $name ) {
		if ( null === get_option( $name, null ) ) {
			add_option( $name, array(), '', true );
			return;
		}
		if ( function_exists( 'wp_set_option_autoload' ) ) {
			wp_set_option_autoload( $name, true );
			return;
		}
		global $wpdb;
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery, WordPress.DB.DirectDatabaseQuery.NoCaching -- WordPress before 6.4 has no function for it.
		$wpdb->update( $wpdb->options, array( 'autoload' => 'yes' ), array( 'option_name' => $name ) );
		wp_cache_delete( 'alloptions', 'options' );
	}
}
