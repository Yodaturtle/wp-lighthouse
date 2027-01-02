<?php
/**
 * Persistent state of the connector.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Reads and writes the pairing state, capabilities, nonces and the local command log.
 *
 * A site can be connected to several Lighthouse instances. Each connection has a slot with
 * its own state, keys, capabilities, nonces, log and catalog; nothing of a slot is readable or
 * changeable through another one. The slot in use is a context that the entry points set
 * (command, poll, report, settings page). Slot 1 uses the option names of earlier versions,
 * so an existing pairing carries on unchanged. What belongs to the site as a whole lives in
 * the global options. All options are stored without autoload.
 */
class LHC_State {

	const OPTION_STATE  = 'lhc_state';
	const OPTION_CAPS   = 'lhc_caps';
	const OPTION_NONCES = 'lhc_nonces';
	const OPTION_LOG    = 'lhc_log';

	/**
	 * Known capabilities in display order. Reading them needs no translation, because the check
	 * of a session runs before the language of the user is known.
	 */
	const CAP_KEYS       = array( 'inventory', 'updates', 'plugins', 'login', 'login_tech', 'settings', 'content', 'users', 'embed', 'staging', 'files', 'backup', 'restore', 'activity' );
	const OPTION_MANAGED = 'lhc_managed';
	const OPTION_SLOTS   = 'lhc_slots';
	const OPTION_GLOBAL  = 'lhc_global';
	const OPTION_OWNERS  = 'lhc_owners';
	const LOG_SIZE       = 100;
	const MAX_SLOTS      = LHC_Cleanup::MAX_SLOTS;

	/**
	 * Option names that exist once per slot.
	 */
	const SLOT_OPTIONS = LHC_Cleanup::SLOT_OPTIONS;

	/**
	 * Settings of the site as a whole, with their defaults.
	 */
	const GLOBAL_DEFAULTS = array(
		'show_menu'         => true,
		'show_updates'      => true,
		'protected'         => false,
		'unlocked_until'    => 0,
		'reassign_to'       => 0,
		'settings_locked'   => false,
		'approval_required' => false,
		// Roles whose accounts the overview of users in Lighthouse lists; empty lists all.
		'overview_roles'    => array(),
		// REST namespaces that stay open to visitors while the REST API is for signed-in users only.
		'rest_open'         => array(),
		// Days the log of commands and the notes about embedded sessions are kept.
		'log_days'          => 90,
		// Days the entries of the activity log stay on the site until Lighthouse has fetched them.
		'activity_days'     => 30,
	);

	const LOG_DAYS_MIN = 1;
	const LOG_DAYS_MAX = 3650;

	/**
	 * Slot in use; null means the default slot.
	 *
	 * @var int|null
	 */
	private static $slot = null;

	/**
	 * Registry of the slots: which exist and which one is the primary instance.
	 *
	 * @return array{list:int[],primary:int}
	 */
	public static function registry() {
		$registry = get_option( self::OPTION_SLOTS, null );
		if ( is_array( $registry ) && isset( $registry['list'] ) && is_array( $registry['list'] ) ) {
			return array(
				'list'    => array_values( array_unique( array_map( 'intval', $registry['list'] ) ) ),
				'primary' => isset( $registry['primary'] ) ? (int) $registry['primary'] : 0,
			);
		}
		// First run of this version: the one pairing of earlier versions becomes slot 1 and the
		// primary instance, and the settings of the site as a whole move to their own option.
		$legacy   = get_option( self::OPTION_STATE, array() );
		$legacy   = is_array( $legacy ) ? $legacy : array();
		$exists   = ! empty( $legacy['site_id'] ) || ! empty( $legacy['tech_user_id'] );
		$registry = array(
			'list'    => $exists ? array( 1 ) : array(),
			'primary' => $exists ? 1 : 0,
		);
		if ( $exists ) {
			$global = array();
			foreach ( array_keys( self::GLOBAL_DEFAULTS ) as $key ) {
				if ( isset( $legacy[ $key ] ) ) {
					$global[ $key ] = $legacy[ $key ];
				}
			}
			add_option( self::OPTION_GLOBAL, $global, '', false );
			$owners  = array();
			$managed = get_option( self::OPTION_MANAGED, array() );
			foreach ( is_array( $managed ) ? $managed : array() as $slug ) {
				$owners[ (string) $slug ] = 1;
			}
			add_option( self::OPTION_OWNERS, $owners, '', false );
			add_option( self::OPTION_SLOTS, $registry, '', false );
		}
		return $registry;
	}

	/**
	 * Stores the registry.
	 *
	 * @param array $registry Registry.
	 */
	private static function save_registry( array $registry ) {
		$registry['list'] = array_values( array_unique( array_map( 'intval', $registry['list'] ) ) );
		sort( $registry['list'] );
		self::put( self::OPTION_SLOTS, $registry );
	}

	/**
	 * Writes an option that is never autoloaded.
	 *
	 * @param string $name  Option name.
	 * @param mixed  $value Value.
	 */
	private static function put( $name, $value ) {
		if ( false === get_option( $name, false ) ) {
			add_option( $name, $value, '', false );
		} else {
			update_option( $name, $value, false );
		}
		// Connections and their mode decide what the start record says.
		if ( self::OPTION_SLOTS === $name || 0 === strpos( $name, self::OPTION_STATE ) ) {
			LHC_Boot::sync();
		}
	}

	/**
	 * All slots, connected or not.
	 *
	 * @return int[]
	 */
	public static function slots() {
		return self::registry()['list'];
	}

	/**
	 * Slots with a working pairing, the primary instance first.
	 *
	 * @param bool $approved_only Leave out connections that still wait for the primary instance.
	 * @return int[]
	 */
	public static function paired_slots( $approved_only = false ) {
		$registry = self::registry();
		$out      = array();
		foreach ( $registry['list'] as $slot ) {
			$state = self::state_of( $slot );
			if ( empty( $state['paired'] ) || empty( $state['instance_key'] ) || empty( $state['site_secret'] ) ) {
				continue;
			}
			if ( $approved_only && isset( $state['approved'] ) && ! $state['approved'] ) {
				continue;
			}
			if ( $slot === $registry['primary'] ) {
				array_unshift( $out, $slot );
			} else {
				$out[] = $slot;
			}
		}
		return $out;
	}

	/**
	 * Whether the site is connected to any Lighthouse instance.
	 *
	 * @return bool
	 */
	public static function any_paired() {
		return (bool) self::paired_slots();
	}

	/**
	 * Slot of the primary instance, or 0 when there is none with a working pairing.
	 *
	 * @return int
	 */
	public static function primary() {
		$primary = self::registry()['primary'];
		return ( $primary && in_array( $primary, self::paired_slots(), true ) ) ? $primary : 0;
	}

	/**
	 * Whether the slot in use belongs to the primary instance.
	 *
	 * @return bool
	 */
	public static function is_primary() {
		return self::slot() === self::primary();
	}

	/**
	 * Makes a connected slot the primary instance.
	 *
	 * @param int $slot Slot.
	 * @return bool
	 */
	public static function set_primary( $slot ) {
		$slot = (int) $slot;
		if ( ! in_array( $slot, self::paired_slots(), true ) ) {
			return false;
		}
		$registry            = self::registry();
		$registry['primary'] = $slot;
		self::save_registry( $registry );
		return true;
	}

	/**
	 * Slot in use.
	 *
	 * @return int
	 */
	public static function slot() {
		if ( null !== self::$slot ) {
			return self::$slot;
		}
		$registry = self::registry();
		if ( $registry['primary'] && in_array( $registry['primary'], $registry['list'], true ) ) {
			return $registry['primary'];
		}
		return $registry['list'] ? $registry['list'][0] : 1;
	}

	/**
	 * Switches to a slot and returns what was set before, to hand back to use_slot() later.
	 *
	 * @param int|null $slot Slot, or null for the default.
	 * @return int|null
	 */
	public static function use_slot( $slot ) {
		$before     = self::$slot;
		self::$slot = null === $slot ? null : (int) $slot;
		return $before;
	}

	/**
	 * Runs a function with a slot in use.
	 *
	 * @param int      $slot Slot.
	 * @param callable $fn   Function.
	 * @return mixed Its result.
	 */
	public static function in_slot( $slot, $fn ) {
		$before = self::use_slot( $slot );
		try {
			return call_user_func( $fn );
		} finally {
			self::use_slot( $before );
		}
	}

	/**
	 * Name of a per-slot option for a slot.
	 *
	 * @param string   $base Name as slot 1 uses it.
	 * @param int|null $slot Slot; the one in use by default.
	 * @return string
	 */
	public static function name( $base, $slot = null ) {
		$slot = null === $slot ? self::slot() : (int) $slot;
		return $slot > 1 ? $base . '_' . $slot : $base;
	}

	/**
	 * Reserves a slot for a new connection. A slot whose pairing ended is used again when it
	 * belonged to the same instance, or when it is the only one there is.
	 *
	 * @param string $instance_id Instance named in the pairing package.
	 * @return int|WP_Error
	 */
	public static function claim_slot( $instance_id ) {
		$registry = self::registry();
		$paired   = self::paired_slots();
		$free     = array_values( array_diff( $registry['list'], $paired ) );
		foreach ( $paired as $slot ) {
			if ( (string) self::state_of( $slot, 'instance_id' ) === (string) $instance_id ) {
				return new WP_Error( 'lhc_known', __( 'This site is already connected to the Lighthouse instance.', 'lighthouse-connector' ) );
			}
		}
		foreach ( $free as $slot ) {
			if ( (string) self::state_of( $slot, 'instance_id' ) === (string) $instance_id ) {
				return $slot;
			}
		}
		if ( ! $paired && $free ) {
			return $free[0];
		}
		for ( $slot = 1; $slot <= self::MAX_SLOTS; $slot++ ) {
			if ( ! in_array( $slot, $registry['list'], true ) ) {
				$registry['list'][] = $slot;
				self::save_registry( $registry );
				return $slot;
			}
		}
		return new WP_Error( 'lhc_slots', __( 'No more Lighthouse instances can be connected to this site.', 'lighthouse-connector' ) );
	}

	/**
	 * Gives back a slot that was reserved for a pairing that did not happen.
	 *
	 * @param int $slot Slot.
	 */
	public static function release_slot( $slot ) {
		$slot = (int) $slot;
		if ( self::state_of( $slot ) ) {
			return;
		}
		$registry         = self::registry();
		$registry['list'] = array_values( array_diff( $registry['list'], array( $slot ) ) );
		self::save_registry( $registry );
	}

	/**
	 * State of one slot, or one value of it.
	 *
	 * @param int         $slot Slot.
	 * @param string|null $key  Key, or null for everything.
	 * @return mixed
	 */
	public static function state_of( $slot, $key = null ) {
		$state = get_option( self::name( self::OPTION_STATE, $slot ), array() );
		$state = is_array( $state ) ? $state : array();
		if ( null === $key ) {
			return $state;
		}
		return isset( $state[ $key ] ) ? $state[ $key ] : '';
	}

	/**
	 * Finds the connection whose instance signed a message.
	 *
	 * @param string $message   Signed bytes.
	 * @param string $signature Detached signature.
	 * @return array{0:int,1:string}|null Slot and "instance" or "recovery".
	 */
	public static function slot_for_signature( $message, $signature ) {
		$slots = self::paired_slots();
		foreach ( $slots as $slot ) {
			if ( LHC_Crypto::verify( $message, $signature, (string) self::state_of( $slot, 'instance_key' ) ) ) {
				return array( $slot, 'instance' );
			}
		}
		foreach ( $slots as $slot ) {
			$recovery = (string) self::state_of( $slot, 'recovery_key' );
			if ( '' !== $recovery && LHC_Crypto::verify( $message, $signature, $recovery ) ) {
				return array( $slot, 'recovery' );
			}
		}
		return null;
	}

	/**
	 * One setting of the site as a whole.
	 *
	 * @param string $key Key of GLOBAL_DEFAULTS.
	 * @return mixed
	 */
	public static function g( $key ) {
		self::registry();
		$global = get_option( self::OPTION_GLOBAL, array() );
		if ( is_array( $global ) && isset( $global[ $key ] ) ) {
			return $global[ $key ];
		}
		return isset( self::GLOBAL_DEFAULTS[ $key ] ) ? self::GLOBAL_DEFAULTS[ $key ] : '';
	}

	/**
	 * Changes settings of the site as a whole.
	 *
	 * @param array $values Values by key of GLOBAL_DEFAULTS.
	 */
	public static function set_g( array $values ) {
		self::registry();
		$global = get_option( self::OPTION_GLOBAL, array() );
		$global = is_array( $global ) ? $global : array();
		self::put( self::OPTION_GLOBAL, array_merge( $global, array_intersect_key( $values, self::GLOBAL_DEFAULTS ) ) );
	}

	/**
	 * Whether the settings of the connector can only be changed from the primary instance.
	 * Without a connected primary instance nothing could lift the lock, so it does not hold then.
	 *
	 * @return bool
	 */
	public static function settings_locked() {
		if ( defined( 'LIGHTHOUSE_CONNECTOR_UNLOCK' ) && LIGHTHOUSE_CONNECTOR_UNLOCK ) {
			return false;
		}
		return (bool) self::g( 'settings_locked' ) && 0 !== self::primary();
	}

	/**
	 * Whether the slot in use may act: further connections wait for the primary instance when
	 * the site asks for that.
	 *
	 * @return bool
	 */
	public static function is_approved() {
		$state = self::get();
		return ! isset( $state['approved'] ) || (bool) $state['approved'];
	}

	/**
	 * Capabilities this connector version understands, with their labels.
	 *
	 * @return array<string,string>
	 */
	public static function known_caps() {
		return array(
			'inventory'  => __( 'Read inventory and status', 'lighthouse-connector' ),
			'updates'    => __( 'Install updates', 'lighthouse-connector' ),
			'plugins'    => __( 'Install, activate, deactivate and delete plugins and themes', 'lighthouse-connector' ),
			'login'      => __( 'Backend sign-in', 'lighthouse-connector' ),
			'login_tech' => __( 'Sign in to the backend as the Lighthouse user', 'lighthouse-connector' ),
			'settings'   => __( 'Change settings of WordPress and prepared plugins', 'lighthouse-connector' ),
			'content'    => __( 'Manage pages, posts, comments and media', 'lighthouse-connector' ),
			'users'      => __( 'Create, change and delete users', 'lighthouse-connector' ),
			'embed'      => __( 'Embed the backend in Lighthouse (beta)', 'lighthouse-connector' ),
			'staging'    => __( 'Create and delete staging copies', 'lighthouse-connector' ),
			'files'      => __( 'Read, change and delete the files of the WordPress folder', 'lighthouse-connector' ),
			'backup'     => __( 'Back up the database and the files of the site', 'lighthouse-connector' ),
			'restore'    => __( 'Restore a backup onto the site, replacing its database and files', 'lighthouse-connector' ),
			'activity'   => __( 'Read the activity of the site: sign-ins and changes, with the account that made them', 'lighthouse-connector' ),
		);
	}

	/**
	 * Returns the pairing state.
	 *
	 * @return array
	 */
	public static function get() {
		return self::state_of( self::slot() );
	}

	/**
	 * Returns one value of the pairing state.
	 *
	 * @param string $key     Key.
	 * @param mixed  $default Default.
	 * @return mixed
	 */
	public static function value( $key, $default = '' ) {
		$state = self::get();
		return isset( $state[ $key ] ) ? $state[ $key ] : $default;
	}

	/**
	 * Merges values into the pairing state.
	 *
	 * @param array $values Values.
	 */
	public static function update( array $values ) {
		self::put( self::name( self::OPTION_STATE ), array_merge( self::get(), $values ) );
	}

	/**
	 * Whether the slot in use has a working pairing.
	 *
	 * @return bool
	 */
	public static function is_paired() {
		$state = self::get();
		return ! empty( $state['paired'] ) && ! empty( $state['instance_key'] ) && ! empty( $state['site_secret'] );
	}

	/**
	 * Ends the pairing of the slot in use. The technical user is locked by destroying its
	 * sessions. Other connections carry on.
	 */
	public static function unpair() {
		$slot = self::slot();
		if ( self::is_primary() ) {
			// The recovery key belongs to the primary instance and goes with its connection.
			delete_option( LHC_Recovery::OPTION );
		}
		self::update(
			array(
				'paired'       => false,
				'instance_key' => '',
				'site_secret'  => '',
				'site_public'  => '',
				'unpaired_at'  => time(),
			)
		);
		self::put( self::name( self::OPTION_CAPS ), array() );
		delete_option( self::name( self::OPTION_NONCES ) );
		LHC_Tech_User::destroy_sessions();
		// Nothing of a former pairing is executed or delivered later.
		LHC_Queue::drop_slot( $slot );
		delete_option( self::name( LHC_Pull::OUTBOX ) );
		delete_option( self::name( LHC_Updates::CATALOG ) );
		if ( ! self::any_paired() ) {
			LHC_Heartbeat::unschedule();
			wp_clear_scheduled_hook( LHC_Queue::HOOK );
		}
		LHC_Pull::sync_schedule();
	}

	/**
	 * Removes a slot with everything that belongs to it: pairing, technical user, log.
	 * Plugins it delivered stay installed and belong to no instance afterwards.
	 *
	 * @param int  $slot Slot.
	 * @param bool $tell Whether to tell the instance; not needed when it asked for this itself.
	 */
	public static function remove_slot( $slot, $tell = true ) {
		$slot = (int) $slot;
		self::in_slot(
			$slot,
			function () use ( $tell ) {
				if ( self::is_paired() ) {
					if ( $tell ) {
						LHC_Heartbeat::goodbye( 'unpaired' );
					}
					self::unpair();
				}
				LHC_Tech_User::delete( (int) self::g( 'reassign_to' ) );
			}
		);
		foreach ( self::SLOT_OPTIONS as $base ) {
			delete_option( self::name( $base, $slot ) );
		}
		LHC_Shared::forget( $slot );
		$owners = self::owners();
		foreach ( $owners as $slug => $owner ) {
			if ( (int) $owner === $slot ) {
				unset( $owners[ $slug ] );
			}
		}
		self::put( self::OPTION_OWNERS, $owners );
		$registry         = self::registry();
		$registry['list'] = array_values( array_diff( $registry['list'], array( $slot ) ) );
		if ( $registry['primary'] === $slot ) {
			$registry['primary'] = 0;
		}
		self::save_registry( $registry );
		LHC_Pull::sync_schedule();
	}

	/**
	 * Capabilities currently granted to Lighthouse.
	 *
	 * @return string[]
	 */
	public static function caps() {
		$caps = get_option( self::name( self::OPTION_CAPS ), array() );
		return is_array( $caps ) ? array_values( array_intersect( self::CAP_KEYS, $caps ) ) : array();
	}

	/**
	 * Stores the granted capabilities. Reading the inventory is always part of a pairing.
	 *
	 * @param string[] $caps Capabilities.
	 */
	public static function set_caps( array $caps ) {
		$caps[] = 'inventory';
		// Signing in as the Lighthouse user is a kind of backend sign-in.
		if ( in_array( 'login_tech', $caps, true ) ) {
			$caps[] = 'login';
		}
		$caps = array_values( array_intersect( self::CAP_KEYS, array_unique( $caps ) ) );
		self::put( self::name( self::OPTION_CAPS ), $caps );
		if ( class_exists( 'LHC_Activity' ) ) {
			LHC_Activity::recheck();
		}
		// Without the capability no browser session of the Lighthouse user may stay open.
		if ( ! in_array( 'login_tech', $caps, true ) && class_exists( 'LHC_Tech_User' ) ) {
			LHC_Tech_User::destroy_sessions();
		}
	}

	/**
	 * Whether the capabilities may only be changed on this site. Without the lock the coupled
	 * Lighthouse instance manages them as well.
	 *
	 * @return bool
	 */
	public static function caps_locked() {
		return (bool) self::value( 'caps_locked', false );
	}

	/**
	 * Whether a capability is granted.
	 *
	 * @param string $cap Capability.
	 * @return bool
	 */
	public static function has_cap( $cap ) {
		return in_array( $cap, self::caps(), true );
	}

	/**
	 * Records a nonce and reports whether it was unused. Expired nonces are dropped.
	 *
	 * @param string $nonce   Nonce.
	 * @param int    $expires Expiry timestamp.
	 * @return bool
	 */
	public static function use_nonce( $nonce, $expires ) {
		$nonces = get_option( self::name( self::OPTION_NONCES ), array() );
		$nonces = is_array( $nonces ) ? $nonces : array();
		$now    = time();
		foreach ( $nonces as $key => $exp ) {
			if ( $exp < $now ) {
				unset( $nonces[ $key ] );
			}
		}
		if ( isset( $nonces[ $nonce ] ) ) {
			return false;
		}
		$nonces[ $nonce ] = (int) $expires;
		self::put( self::name( self::OPTION_NONCES ), $nonces );
		return true;
	}

	/**
	 * Appends an entry to the local command log that site administrators can inspect.
	 *
	 * @param string $command Command name.
	 * @param string $actor   Person who triggered it in Lighthouse.
	 * @param bool   $ok      Result.
	 * @param string $message Short result text.
	 */
	public static function log( $command, $actor, $ok, $message ) {
		$log = get_option( self::name( self::OPTION_LOG ), array() );
		$log = is_array( $log ) ? $log : array();
		array_unshift(
			$log,
			array(
				't'   => time(),
				'cmd' => sanitize_text_field( $command ),
				'by'  => sanitize_text_field( $actor ),
				'ok'  => (bool) $ok,
				'msg' => sanitize_text_field( mb_substr( (string) $message, 0, 300 ) ),
			)
		);
		self::put( self::name( self::OPTION_LOG ), self::within_period( $log ) );
	}

	/**
	 * Days the log is kept; 0 keeps it for good.
	 *
	 * @return int
	 */
	public static function log_days() {
		$days = (int) self::g( 'log_days' );
		return 0 === $days || ( $days >= self::LOG_DAYS_MIN && $days <= self::LOG_DAYS_MAX ) ? $days : (int) self::GLOBAL_DEFAULTS['log_days'];
	}

	/**
	 * Turns an entered retention period into one that may be stored: 0 for good, otherwise
	 * a number of days within the range.
	 *
	 * @param mixed $days    Entered days.
	 * @param bool  $forever Whether the log is to be kept for good.
	 * @return int
	 */
	public static function clean_log_days( $days, $forever ) {
		if ( $forever ) {
			return 0;
		}
		$days = absint( $days );
		return 0 === $days ? (int) self::GLOBAL_DEFAULTS['log_days'] : max( self::LOG_DAYS_MIN, min( self::LOG_DAYS_MAX, $days ) );
	}

	/**
	 * The time before which entries of a log are dropped; 0 when the log is kept for good.
	 *
	 * @return int
	 */
	public static function log_oldest() {
		$days = self::log_days();
		return 0 === $days ? 0 : time() - $days * DAY_IN_SECONDS;
	}

	/**
	 * Drops the entries of a log that are older than the retention period or beyond its size.
	 *
	 * @param array $log Entries, newest first.
	 * @return array
	 */
	private static function within_period( array $log ) {
		$oldest = self::log_oldest();
		$kept   = array();
		foreach ( $log as $entry ) {
			if ( is_array( $entry ) && isset( $entry['t'] ) && (int) $entry['t'] >= $oldest ) {
				$kept[] = $entry;
			}
		}
		return array_slice( $kept, 0, self::LOG_SIZE );
	}

	/**
	 * Applies the retention period to the logs of all connections. Runs with the heartbeat, so
	 * entries also go when no new ones are written.
	 */
	public static function prune_logs() {
		LHC_Events::prune();
		LHC_Activity::prune();
		LHC_Pack::prune();
		LHC_Files::prune();
		LHC_Backup::prune();
		LHC_Restore::prune();
		LHC_Temp::sweep();
		foreach ( self::slots() as $slot ) {
			self::in_slot(
				$slot,
				function () {
					$name = self::name( self::OPTION_LOG );
					$log  = get_option( $name, array() );
					if ( ! is_array( $log ) || ! $log ) {
						return;
					}
					$kept = self::within_period( $log );
					if ( count( $kept ) !== count( $log ) ) {
						self::put( $name, $kept );
					}
				}
			);
		}
	}

	/**
	 * Returns the local command log, newest first.
	 *
	 * @return array
	 */
	public static function get_log() {
		$log = get_option( self::name( self::OPTION_LOG ), array() );
		return is_array( $log ) ? $log : array();
	}

	/**
	 * Which connection delivered which plugin: slug => slot. Only that instance delivers
	 * packages and updates for it.
	 *
	 * @return array<string,int>
	 */
	public static function owners() {
		self::registry();
		$owners = get_option( self::OPTION_OWNERS, array() );
		return is_array( $owners ) ? array_map( 'intval', $owners ) : array();
	}

	/**
	 * Slot that delivered a plugin, or 0.
	 *
	 * @param string $slug Plugin slug.
	 * @return int
	 */
	public static function owner( $slug ) {
		$owners = self::owners();
		return isset( $owners[ $slug ] ) ? (int) $owners[ $slug ] : 0;
	}

	/**
	 * Records that the slot in use delivered a plugin, or that it belongs to nobody any more.
	 *
	 * @param string $slug  Plugin slug.
	 * @param bool   $owned False to clear the entry.
	 */
	public static function set_owner( $slug, $owned = true ) {
		$owners = self::owners();
		if ( $owned ) {
			$owners[ (string) $slug ] = self::slot();
		} else {
			unset( $owners[ (string) $slug ] );
		}
		self::put( self::OPTION_OWNERS, $owners );
	}
}
