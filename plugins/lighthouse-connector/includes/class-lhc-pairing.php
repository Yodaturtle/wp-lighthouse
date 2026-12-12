<?php
/**
 * Pairing with a Lighthouse instance.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Establishes trust once. The pairing package comes from Lighthouse and holds its
 * address, its public keys and a one-time code. This site creates its own key pair;
 * the secret half never leaves the site.
 */
class LHC_Pairing {

	const PREFIX = 'LHPAIR1.';

	/**
	 * Decodes and validates a pairing package.
	 *
	 * @param string $encoded Text block from Lighthouse.
	 * @return array|WP_Error
	 */
	public static function decode( $encoded ) {
		$encoded = preg_replace( '/\s+/', '', (string) $encoded );
		if ( 0 !== strpos( $encoded, self::PREFIX ) ) {
			return new WP_Error( 'lhc_package', __( 'This is not a pairing package.', 'lighthouse-connector' ) );
		}
		$b64 = strtr( substr( $encoded, strlen( self::PREFIX ) ), '-_', '+/' );
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode
		$json    = base64_decode( $b64 . str_repeat( '=', ( 4 - strlen( $b64 ) % 4 ) % 4 ), true );
		$package = false !== $json ? json_decode( $json, true ) : null;
		if ( ! is_array( $package ) ) {
			return new WP_Error( 'lhc_package', __( 'The pairing package is damaged.', 'lighthouse-connector' ) );
		}
		foreach ( array( 'url', 'instance', 'instance_key', 'site', 'code', 'exp' ) as $key ) {
			if ( empty( $package[ $key ] ) ) {
				return new WP_Error( 'lhc_package', __( 'The pairing package is incomplete.', 'lighthouse-connector' ) );
			}
		}
		if ( (int) $package['v'] !== LHC_PROTOCOL ) {
			return new WP_Error( 'lhc_package', __( 'The pairing package comes from an unsupported Lighthouse version.', 'lighthouse-connector' ) );
		}
		if ( (int) $package['exp'] < time() ) {
			return new WP_Error( 'lhc_package', __( 'The pairing package has expired. Please create a new one in Lighthouse.', 'lighthouse-connector' ) );
		}
		$scheme   = wp_parse_url( (string) $package['url'], PHP_URL_SCHEME );
		$insecure = defined( 'LIGHTHOUSE_CONNECTOR_ALLOW_INSECURE' ) && LIGHTHOUSE_CONNECTOR_ALLOW_INSECURE;
		if ( 'https' !== $scheme && ! ( $insecure && 'http' === $scheme ) ) {
			return new WP_Error( 'lhc_package', __( 'The address of Lighthouse must start with https://.', 'lighthouse-connector' ) );
		}
		return $package;
	}

	/**
	 * Pairs this site using a pairing package.
	 *
	 * @param string $encoded Text block from Lighthouse.
	 * @return string|WP_Error Fingerprint to compare with Lighthouse.
	 */
	public static function pair( $encoded ) {
		$package = self::decode( $encoded );
		if ( is_wp_error( $package ) ) {
			return $package;
		}
		// Every instance gets a connection of its own, with a key of its own; nothing of an existing one is touched.
		foreach ( LHC_State::paired_slots() as $other ) {
			if ( hash_equals( (string) LHC_State::state_of( $other, 'instance_key' ), (string) $package['instance_key'] ) ) {
				return new WP_Error( 'lhc_known', __( 'This site is already connected to the Lighthouse instance.', 'lighthouse-connector' ) );
			}
		}
		$had_primary = 0 !== LHC_State::primary();
		$others      = LHC_State::paired_slots();
		$known       = LHC_State::slots();
		$slot        = LHC_State::claim_slot( sanitize_text_field( (string) $package['instance'] ) );
		if ( is_wp_error( $slot ) ) {
			return $slot;
		}
		$before = LHC_State::use_slot( $slot );
		try {
			$result = self::pair_slot( $package, $had_primary, (bool) $others );
		} finally {
			LHC_State::use_slot( $before );
		}
		if ( is_wp_error( $result ) && ! in_array( $slot, $known, true ) ) {
			// Nothing came of it: the slot reserved for it is given back.
			LHC_State::release_slot( $slot );
		}
		return $result;
	}

	/**
	 * Pairs the slot in use.
	 *
	 * @param array $package     Decoded pairing package.
	 * @param bool  $had_primary Whether a primary instance is connected already.
	 * @param bool  $shared      Whether other instances are connected already.
	 * @return string|WP_Error Fingerprint to compare with Lighthouse.
	 */
	private static function pair_slot( array $package, $had_primary, $shared ) {
		$keys = LHC_Crypto::new_keypair();
		$url  = untrailingslashit( esc_url_raw( (string) $package['url'] ) );
		$body = wp_json_encode(
			array(
				'site'              => (string) $package['site'],
				'code'              => (string) $package['code'],
				'site_key'          => $keys['public'],
				'site_url'          => site_url(),
				'endpoint'          => rest_url( LHC_Rest::ROUTE_NAMESPACE . '/' ),
				'connector_version' => LHC_VERSION,
			)
		);

		$response = wp_remote_post(
			$url . '/connector/v1/pair',
			array(
				'timeout' => 20,
				'headers' => array( 'Content-Type' => 'application/json' ),
				'body'    => $body,
			)
		);
		if ( is_wp_error( $response ) ) {
			return new WP_Error( 'lhc_unreachable', sprintf( __( 'Lighthouse is not reachable from this site: %s', 'lighthouse-connector' ), $response->get_error_message() ) );
		}
		$raw  = (string) wp_remote_retrieve_body( $response );
		$code = (int) wp_remote_retrieve_response_code( $response );
		if ( 200 !== $code ) {
			return new WP_Error( 'lhc_rejected', sprintf( __( 'Lighthouse rejected the pairing. The pairing package is invalid, expired or already used, or the address entered in Lighthouse does not match this site (%s).', 'lighthouse-connector' ), wp_parse_url( site_url(), PHP_URL_HOST ) ) );
		}
		// The answer must be signed by the key named in the package; otherwise some
		// other server answered and nothing is stored.
		$signature = (string) wp_remote_retrieve_header( $response, LHC_Rest::SIGNATURE );
		$answer    = json_decode( $raw, true );
		if ( ! LHC_Crypto::verify( $raw, $signature, (string) $package['instance_key'] ) || ! is_array( $answer ) || empty( $answer['ok'] ) || (string) $answer['site'] !== (string) $package['site'] ) {
			return new WP_Error( 'lhc_signature', __( 'The answer does not come from the Lighthouse instance in the pairing package.', 'lighthouse-connector' ) );
		}

		LHC_State::update(
			array(
				'paired'         => true,
				'url'            => $url,
				'instance_id'    => sanitize_text_field( (string) $package['instance'] ),
				'instance_name'  => isset( $package['instance_name'] ) ? sanitize_text_field( (string) $package['instance_name'] ) : 'Lighthouse',
				'instance_key'   => (string) $package['instance_key'],
				'recovery_key'   => isset( $package['recovery_key'] ) ? (string) $package['recovery_key'] : '',
				'rekey_counter'  => 0,
				'site_id'        => sanitize_text_field( (string) $package['site'] ),
				'site_secret'    => $keys['secret'],
				'site_public'    => $keys['public'],
				'paired_at'      => time(),
				'paired_by'      => get_current_user_id(),
				'hide_tech_user' => ! empty( $package['hide_tech_user'] ),
				'last_contact'   => 0,
				'mode'           => isset( $package['mode'] ) && 'pull' === $package['mode'] ? 'pull' : 'push',
				'last_poll'      => 0,
				// Where the primary instance manages the further ones, a new instance waits for its
				// approval and cannot change what it may do on its own.
				'caps_locked'    => (bool) ( $had_primary && LHC_State::g( 'approval_required' ) ),
				'approved'       => ! ( $had_primary && LHC_State::g( 'approval_required' ) ),
			)
		);
		delete_option( LHC_State::name( LHC_Pull::OUTBOX ) );
		delete_option( LHC_State::name( LHC_State::OPTION_NONCES ) );
		delete_option( LHC_State::name( LHC_Updates::CATALOG ) );
		if ( ! $shared ) {
			// The only instance of a site is its primary instance.
			LHC_State::set_primary( LHC_State::slot() );
		}
		$caps = isset( $package['capabilities'] ) && is_array( $package['capabilities'] ) ? array_map( 'strval', $package['capabilities'] ) : array();
		LHC_State::set_caps( $caps );
		if ( in_array( 'login', $caps, true ) ) {
			LHC_Tech_User::ensure();
		}
		LHC_Heartbeat::schedule();
		LHC_Pull::sync_schedule();
		if ( ! $shared && isset( $package['presets'] ) && is_array( $package['presets'] ) ) {
			self::apply_presets( $package['presets'] );
		}
		LHC_State::log( 'pair', wp_get_current_user()->user_login, true, LHC_State::is_approved() ? __( 'Paired with Lighthouse', 'lighthouse-connector' ) : __( 'Paired with Lighthouse, waiting for approval by the primary instance', 'lighthouse-connector' ) );

		return LHC_Crypto::fingerprint( (string) $package['instance_key'], $keys['public'] );
	}

	// Settings of the connector that belong to one site and never arrive as presets.
	const PRESETS_LEFT_OUT = array( 'hide_tech_user', 'trusted_proxies', 'reassign_to' );

	/**
	 * Takes over the settings of the connector that came with the pairing package. They pass the
	 * same checks as settings sent by Lighthouse; what does not fit this site stays as it is.
	 * Only the first instance of a site brings presets: the settings belong to the primary instance.
	 *
	 * @param array $presets Field key => value.
	 */
	private static function apply_presets( array $presets ) {
		$providers = LHC_Admin::provider( array(), LHC_Settings::VERSION );
		$provider  = isset( $providers[ LHC_Admin::SLUG ] ) ? $providers[ LHC_Admin::SLUG ] : null;
		if ( ! $provider || ! is_callable( $provider['set'] ) ) {
			return;
		}
		$known = array();
		foreach ( $provider['fields'] as $field ) {
			$type = isset( $field['type'] ) ? $field['type'] : '';
			if ( in_array( $type, array( 'info', 'action' ), true ) || ! empty( $field['readonly'] ) || in_array( $field['key'], self::PRESETS_LEFT_OUT, true ) ) {
				continue;
			}
			$known[ $field['key'] ] = $type;
		}
		$values = array();
		foreach ( $presets as $key => $value ) {
			if ( ! is_string( $key ) || ! isset( $known[ $key ] ) ) {
				continue;
			}
			if ( is_array( $value ) ) {
				$value = array_values( array_filter( $value, 'is_scalar' ) );
			} elseif ( ! is_scalar( $value ) ) {
				continue;
			}
			$values[ $key ] = $value;
		}
		if ( isset( $values['overview_roles'] ) && is_array( $values['overview_roles'] ) ) {
			// Roles this site does not have are left out.
			$values['overview_roles'] = array_values( array_intersect( array_map( 'strval', $values['overview_roles'] ), array_keys( LHC_Admin::role_options() ) ) );
		}
		// The security headers are checked as a group; a group this site refuses does not hold up the rest.
		$groups = array( array(), array() );
		foreach ( $values as $key => $value ) {
			$groups[ 0 === strpos( $key, 'headers_' ) ? 1 : 0 ][ $key ] = $value;
		}
		$taken = 0;
		foreach ( $groups as $group ) {
			if ( ! $group ) {
				continue;
			}
			$result = call_user_func( $provider['set'], $group );
			if ( is_wp_error( $result ) ) {
				LHC_State::log( 'presets', 'connector', false, sprintf( __( 'Presets of the pairing package not applied: %s', 'lighthouse-connector' ), $result->get_error_message() ) );
				continue;
			}
			$taken += count( $group );
		}
		if ( $taken ) {
			LHC_State::log( 'presets', 'connector', true, sprintf( __( 'Presets of the pairing package applied: %d settings', 'lighthouse-connector' ), $taken ) );
		}
	}
}
