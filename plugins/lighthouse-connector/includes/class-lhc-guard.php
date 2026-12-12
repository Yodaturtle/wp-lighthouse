<?php
/**
 * Protection against deactivation and complete removal.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Lighthouse can protect the connector against deactivation and deletion. While the
 * protection is on, nobody can switch the plugin off in WordPress, not even an administrator;
 * a release code created in Lighthouse allows it for 15 minutes. The constant
 * LIGHTHOUSE_CONNECTOR_DISABLED in wp-config.php stays the emergency switch for whoever has
 * access to the server. Lighthouse can also remove the connector completely.
 */
class LHC_Guard {

	const UNLOCK_PREFIX = 'LHUNLOCK1.';
	const UNLOCK_WINDOW = 900;

	/**
	 * True while Lighthouse itself works on the plugin (updates, removal).
	 *
	 * @var bool
	 */
	public static $bypass = false;

	/**
	 * Whether the removal was requested in this request.
	 *
	 * @var bool
	 */
	private static $removing = false;

	/**
	 * Slot of the connection that asked for the removal.
	 *
	 * @var int
	 */
	private static $asked_by = 0;

	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_filter( 'pre_update_option_active_plugins', array( __CLASS__, 'keep_active' ), 10, 2 );
		// WordPress runs the uninstall routine before "delete_plugin", so both are guarded.
		add_action( 'pre_uninstall_plugin', array( __CLASS__, 'block_delete' ) );
		add_action( 'delete_plugin', array( __CLASS__, 'block_delete' ) );
		add_filter( 'plugin_action_links_' . plugin_basename( LHC_FILE ), array( __CLASS__, 'action_links' ), 20 );
	}

	/**
	 * Whether Lighthouse switched the protection on.
	 *
	 * @return bool
	 */
	public static function is_protected() {
		// The primary instance sets the protection and issues the release codes; without it nothing is locked.
		return 0 !== LHC_State::primary() && (bool) LHC_State::g( 'protected' );
	}

	/**
	 * End of a release window, 0 when there is none.
	 *
	 * @return int
	 */
	public static function unlocked_until() {
		$until = (int) LHC_State::g( 'unlocked_until' );
		return $until > time() ? $until : 0;
	}

	/**
	 * Whether deactivating and deleting are blocked right now.
	 *
	 * @return bool
	 */
	public static function locked() {
		return self::is_protected() && ! self::unlocked_until() && ! self::$bypass && ! lhc_is_disabled();
	}

	/**
	 * Keeps the connector in the list of active plugins while it is protected.
	 *
	 * @param mixed $new New value.
	 * @param mixed $old Old value.
	 * @return mixed
	 */
	public static function keep_active( $new, $old ) {
		$self = plugin_basename( LHC_FILE );
		if ( self::locked() && is_array( $old ) && is_array( $new ) && in_array( $self, $old, true ) && ! in_array( $self, $new, true ) ) {
			$new[] = $self;
			LHC_State::log( 'protect', wp_get_current_user()->user_login, false, __( 'Deactivation prevented', 'lighthouse-connector' ) );
		}
		return $new;
	}

	/**
	 * Stops the deletion of the connector while it is protected.
	 *
	 * @param string $file Plugin file being deleted.
	 */
	public static function block_delete( $file ) {
		if ( self::locked() && plugin_basename( LHC_FILE ) === $file ) {
			LHC_State::log( 'protect', wp_get_current_user()->user_login, false, __( 'Deletion prevented', 'lighthouse-connector' ) );
			wp_die( esc_html( __( 'The WP Lighthouse Connector is protected against deletion. To delete it, enter an unlock code from Lighthouse or the recovery key in the connector settings.', 'lighthouse-connector' ) ), 403 );
		}
	}

	/**
	 * Replaces the links for deactivating and deleting while the connector is protected.
	 *
	 * @param array $links Links of the plugin row.
	 * @return array
	 */
	public static function action_links( $links ) {
		if ( self::locked() ) {
			unset( $links['deactivate'], $links['delete'] );
			$links['lhc_protected'] = __( '<span>Protected</span>', 'lighthouse-connector' );
		}
		return $links;
	}

	/**
	 * Switches the protection on or off (command of Lighthouse).
	 *
	 * @param bool $on New state.
	 */
	public static function set_protected( $on ) {
		LHC_State::set_g(
			array(
				'protected'      => (bool) $on,
				'unlocked_until' => 0,
			)
		);
		LHC_State::log( 'protect', '', true, $on ? __( 'Protection against deactivation switched on', 'lighthouse-connector' ) : __( 'Protection against deactivation switched off', 'lighthouse-connector' ) );
	}

	/**
	 * Checks a release code from Lighthouse and opens the release window.
	 *
	 * @param string $code Code as shown in Lighthouse.
	 * @return true|WP_Error
	 */
	public static function unlock( $code ) {
		$code  = trim( (string) $code );
		$parts = explode( '.', $code );
		$fail  = new WP_Error( 'lhc_unlock', __( 'The unlock code is invalid, expired or already used.', 'lighthouse-connector' ) );
		// The code comes from the primary instance: it is the one that protects the connector.
		$primary = LHC_State::primary();
		if ( ! $primary ) {
			return new WP_Error( 'lhc_unlock', __( 'The site has no primary instance that could issue an unlock code.', 'lighthouse-connector' ) );
		}
		$before = LHC_State::use_slot( $primary );
		try {
			return self::check_unlock( $code, $parts, $fail );
		} finally {
			LHC_State::use_slot( $before );
		}
	}

	/**
	 * Checks a release code against the connection in use.
	 *
	 * @param string   $code  Code from Lighthouse.
	 * @param string[] $parts Its parts.
	 * @param WP_Error $fail  Answer for every invalid code.
	 * @return true|WP_Error
	 */
	private static function check_unlock( $code, array $parts, $fail ) {
		if ( 0 !== strpos( $code, self::UNLOCK_PREFIX ) || 3 !== count( $parts ) ) {
			return $fail;
		}
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode
		$body = base64_decode( strtr( $parts[1], '-_', '+/' ), true );
		if ( false === $body || ! LHC_Crypto::verify( $body, $parts[2], (string) LHC_State::value( 'instance_key' ) ) ) {
			return $fail;
		}
		$data = json_decode( $body, true );
		$now  = time();
		if ( ! is_array( $data ) || 'unlock' !== ( isset( $data['purpose'] ) ? $data['purpose'] : '' )
			|| (string) ( isset( $data['site'] ) ? $data['site'] : '' ) !== (string) LHC_State::value( 'site_id' )
			|| (string) ( isset( $data['instance'] ) ? $data['instance'] : '' ) !== (string) LHC_State::value( 'instance_id' )
			|| empty( $data['nonce'] ) || (int) $data['exp'] < $now || (int) $data['exp'] - (int) $data['iat'] > 3600
			|| ! LHC_State::use_nonce( (string) $data['nonce'], (int) $data['exp'] + 120 ) ) {
			return $fail;
		}
		LHC_State::set_g( array( 'unlocked_until' => $now + self::UNLOCK_WINDOW ) );
		LHC_State::log( 'protect', wp_get_current_user()->user_login, true, __( 'Deactivation allowed with unlock code', 'lighthouse-connector' ) );
		return true;
	}

	/**
	 * Accepts the removal requested by Lighthouse. The removal itself runs when the request ends,
	 * after the signed answer is out; without the keys of the site it could no longer be signed.
	 *
	 * @return array Answer for Lighthouse.
	 */
	public static function request_removal() {
		self::$removing = true;
		self::$asked_by = LHC_State::slot();
		register_shutdown_function( array( __CLASS__, 'remove' ) );
		$tech = LHC_Tech_User::id();
		return array(
			'message' => __( 'The connector now removes itself completely.', 'lighthouse-connector' ),
			'steps'   => array_values(
				array_filter(
					array(
						$tech ? sprintf( __( 'The technical user is deleted, their content goes to %s', 'lighthouse-connector' ), self::recipient_name() ) : '',
						__( 'Settings, log, queue and cache are deleted', 'lighthouse-connector' ),
						__( 'Schedules are removed', 'lighthouse-connector' ),
						__( 'The plugin is deactivated and deleted', 'lighthouse-connector' ),
					)
				)
			),
		);
	}

	/**
	 * Whether the removal was requested in this request.
	 *
	 * @return bool
	 */
	public static function removing() {
		return self::$removing;
	}

	/**
	 * Name of the administrator who receives the content of the technical user.
	 *
	 * @return string
	 */
	private static function recipient_name() {
		$options = LHC_Admin::reassign_options();
		$id      = (string) (int) LHC_State::g( 'reassign_to' );
		if ( '0' !== $id && isset( $options[ $id ] ) ) {
			return $options[ $id ];
		}
		return __( 'the first administrator', 'lighthouse-connector' );
	}

	/**
	 * Removes everything the connector created, then deactivates and deletes it.
	 */
	public static function remove() {
		if ( ! self::$removing ) {
			return;
		}
		self::$removing = false;
		self::$bypass   = true;
		$reassign       = (int) LHC_State::g( 'reassign_to' );
		$asking         = self::$asked_by;
		foreach ( LHC_State::slots() as $slot ) {
			LHC_State::in_slot(
				$slot,
				function () use ( $reassign, $slot, $asking ) {
					// Every other instance learns that the connector goes; the one that asked knows.
					if ( $slot !== $asking ) {
						LHC_Heartbeat::goodbye( 'removed' );
					}
					LHC_Tech_User::delete( $reassign );
				}
			);
		}
		self::delete_data();
		require_once ABSPATH . 'wp-admin/includes/file.php';
		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		$self = plugin_basename( LHC_FILE );
		deactivate_plugins( $self, true );
		if ( 'direct' === get_filesystem_method() && WP_Filesystem() ) {
			delete_plugins( array( $self ) );
		}
	}

	/**
	 * Deletes the options, transients, schedules, files and backups of the connector.
	 */
	public static function delete_data() {
		LHC_Cleanup::run();
	}
}
