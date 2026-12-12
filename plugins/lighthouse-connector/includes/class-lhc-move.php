<?php
/**
 * Moves the site to a new address: every reference to the old address in the database is
 * rewritten in steps, the options with the address of the site come last. Lighthouse makes
 * sure beforehand that the site answers under the new address.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Moving the site to a new address.
 */
class LHC_Move {

	/**
	 * Option holding the state of a move under way.
	 */
	const OPTION = 'lhc_move';

	/**
	 * Starts a move. One that was under way is dropped.
	 *
	 * @param array $args home: the new address.
	 * @return array|WP_Error
	 */
	public static function start( array $args ) {
		if ( defined( 'WP_HOME' ) || defined( 'WP_SITEURL' ) ) {
			return new WP_Error( 'lhc_move', __( 'The address of the site is fixed in wp-config.php (WP_HOME or WP_SITEURL) and has to be changed there.', 'lighthouse-connector' ) );
		}
		$to = self::address( isset( $args['home'] ) ? (string) $args['home'] : '' );
		if ( '' === $to ) {
			return new WP_Error( 'lhc_args', __( 'The new address is not valid.', 'lighthouse-connector' ) );
		}
		$from = untrailingslashit( home_url() );
		if ( strtolower( $from ) === strtolower( $to ) ) {
			return new WP_Error( 'lhc_args', __( 'The site already has this address.', 'lighthouse-connector' ) );
		}
		global $wpdb;
		$tables = LHC_Staging::live_tables()['tables'];
		// The options with the address of the site come last, so the site keeps working until the end.
		$tables   = array_values( array_diff( $tables, array( $wpdb->options ) ) );
		$tables[] = $wpdb->options;
		$root     = untrailingslashit( wp_normalize_path( ABSPATH ) );
		$state    = array(
			'from'      => array(
				'home' => $from,
				'root' => $root,
			),
			'to'        => array(
				'home' => $to,
				'root' => $root,
			),
			'rewrite_t' => $tables,
			'rewrite_i' => 0,
			'cursor'    => null,
			'offset'    => 0,
			'rewritten' => 0,
			'phase'     => 'rewrite',
			'started'   => time(),
		);
		update_option( self::OPTION, $state, false );
		LHC_State::log( 'move', '', true, sprintf( __( 'Moving the site from %1$s to %2$s', 'lighthouse-connector' ), $from, $to ) );
		return self::status( $state );
	}

	/**
	 * Works for a few seconds on the move.
	 *
	 * @return array|WP_Error
	 */
	public static function step() {
		$state = get_option( self::OPTION );
		if ( ! is_array( $state ) || empty( $state['phase'] ) ) {
			return new WP_Error( 'lhc_state', __( 'No move is under way.', 'lighthouse-connector' ) );
		}
		if ( 'done' === $state['phase'] ) {
			return self::status( $state );
		}
		$result = LHC_Restore::rewrite_step( $state );
		if ( true !== $result ) {
			delete_option( self::OPTION );
			LHC_State::log( 'move', '', false, (string) $result );
			return new WP_Error( 'lhc_move', (string) $result );
		}
		if ( 'finish' === $state['phase'] ) {
			// The address options themselves, in case the rows held them in another spelling.
			update_option( 'home', $state['to']['home'] );
			if ( 0 === stripos( (string) get_option( 'siteurl' ), $state['from']['home'] ) || '' === (string) get_option( 'siteurl' ) ) {
				update_option( 'siteurl', $state['to']['home'] . substr( (string) get_option( 'siteurl' ), strlen( $state['from']['home'] ) ) );
			}
			wp_cache_flush();
			delete_option( 'rewrite_rules' );
			$state['phase'] = 'done';
			LHC_State::log( 'move', '', true, sprintf( __( 'Site moved to %1$s; %2$d rows with addresses changed', 'lighthouse-connector' ), $state['to']['home'], $state['rewritten'] ) );
			delete_option( self::OPTION );
			return self::status( $state );
		}
		update_option( self::OPTION, $state, false );
		return self::status( $state );
	}

	/**
	 * What the site reports about the move.
	 *
	 * @param array $state State.
	 * @return array
	 */
	private static function status( array $state ) {
		return array(
			'status'    => 'done' === $state['phase'] ? 'done' : 'working',
			'table'     => (int) $state['rewrite_i'],
			'tables'    => count( (array) $state['rewrite_t'] ),
			'rewritten' => (int) $state['rewritten'],
			'home'      => (string) $state['to']['home'],
		);
	}

	/**
	 * A new address as the site would store it: http or https, a host, an optional path, without
	 * query, fragment, user or port beyond the usual form.
	 *
	 * @param string $raw Address.
	 * @return string The address without trailing slash, or an empty string.
	 */
	private static function address( $raw ) {
		$raw   = trim( $raw );
		$parts = wp_parse_url( $raw );
		if ( ! is_array( $parts ) || empty( $parts['host'] ) || empty( $parts['scheme'] ) || ! in_array( strtolower( $parts['scheme'] ), array( 'http', 'https' ), true ) ) {
			return '';
		}
		if ( isset( $parts['query'] ) || isset( $parts['fragment'] ) || isset( $parts['user'] ) || isset( $parts['pass'] ) ) {
			return '';
		}
		if ( ! preg_match( '/^[A-Za-z0-9.-]+$/', $parts['host'] ) ) {
			return '';
		}
		$out = strtolower( $parts['scheme'] ) . '://' . strtolower( $parts['host'] ) . ( isset( $parts['port'] ) ? ':' . (int) $parts['port'] : '' );
		if ( isset( $parts['path'] ) && '' !== trim( $parts['path'], '/' ) ) {
			if ( ! preg_match( '#^[A-Za-z0-9/_.~-]+$#', $parts['path'] ) ) {
				return '';
			}
			$out .= '/' . trim( $parts['path'], '/' );
		}
		return $out;
	}
}
