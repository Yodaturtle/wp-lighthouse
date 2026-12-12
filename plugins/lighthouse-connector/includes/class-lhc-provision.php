<?php
/**
 * Pairs the site by itself when the connector was delivered with a pairing package.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Lighthouse can hand out the connector with a pairing package inside. The connector uses that
 * package once, as if it had been pasted on its page, and removes the file. The file is PHP, so
 * the web server gives nothing away when somebody asks for it.
 */
class LHC_Provision {

	const FILE  = 'lhc-provision.php';
	const RETRY = 'lhc_provision_retry';

	/**
	 * Path of the file with the pairing package.
	 *
	 * @return string
	 */
	private static function path() {
		return LHC_DIR . self::FILE;
	}

	/**
	 * Whether a pairing package came with the connector.
	 *
	 * @return bool
	 */
	public static function pending() {
		return is_file( self::path() );
	}

	/**
	 * Uses the pairing package that came with the connector. A package Lighthouse cannot be
	 * reached with stays for a later attempt; every other one is used up.
	 */
	public static function run() {
		if ( ! self::pending() || lhc_is_disabled() || get_transient( self::RETRY ) ) {
			return;
		}
		$package = include self::path();
		if ( ! is_string( $package ) || '' === $package ) {
			self::remove();
			return;
		}
		$result = LHC_Pairing::pair( $package );
		if ( is_wp_error( $result ) && 'lhc_unreachable' === $result->get_error_code() ) {
			// Lighthouse may be out of reach for a moment; the next page view of the backend tries again.
			set_transient( self::RETRY, 1, 5 * MINUTE_IN_SECONDS );
			LHC_State::log( 'pair', 'connector', false, $result->get_error_message() );
			return;
		}
		self::remove();
		if ( is_wp_error( $result ) ) {
			LHC_State::log( 'pair', 'connector', false, $result->get_error_message() );
			return;
		}
		LHC_State::log( 'pair', 'connector', true, __( 'Paired with the pairing package that came with the connector.', 'lighthouse-connector' ) );
	}

	/**
	 * Removes the file with the pairing package; where it cannot be deleted, its content goes.
	 */
	private static function remove() {
		$path = self::path();
		wp_delete_file( $path );
		if ( is_file( $path ) ) {
			file_put_contents( $path, "<?php\n" ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- a file of the plugin itself.
		}
		delete_transient( self::RETRY );
	}
}
