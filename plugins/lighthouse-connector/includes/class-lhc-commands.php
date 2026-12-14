<?php
/**
 * Command dispatcher.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Maps verified commands to actions and enforces the capabilities granted on this site.
 * Coupling the site hands the capabilities to Lighthouse: it sets them with the pairing
 * package and may change them later. A local administrator can lock them on the settings
 * page of the connector; then only that page changes them.
 */
class LHC_Commands {

	/**
	 * Capability each command needs. Commands not listed here are unknown.
	 *
	 * @param string $command Command name.
	 * @param array  $args    Arguments.
	 * @return string|null Capability, an empty string when none is needed, null for unknown commands.
	 */
	public static function required_cap( $command, array $args ) {
		switch ( $command ) {
			case 'ping':
			case 'unpair':
			case 'mode.set':
			case 'protect.set':
			case 'recovery.set':
			case 'caps.set':
			case 'uninstall':
			case 'instances.approve':
			case 'instances.remove':
			case 'instances.caps':
				return '';
			case 'report':
				return 'inventory';
			case 'plugin.update':
			case 'theme.update':
			case 'translations.update':
			case 'core.update':
				return 'updates';
			case 'plugin.install':
				// Replacing an installed plugin is an update, adding a new one is plugin management.
				$slug = isset( $args['slug'] ) ? (string) $args['slug'] : '';
				return ( '' !== $slug && LHC_Installer::file_for_slug( $slug ) ) ? 'updates' : 'plugins';
			case 'plugin.activate':
			case 'plugin.deactivate':
			case 'plugin.delete':
			case 'theme.install':
				// Replacing an installed theme with a package of Lighthouse is an update.
				$theme = isset( $args['slug'] ) && is_scalar( $args['slug'] ) ? (string) $args['slug'] : '';
				return ( 'repo' === ( isset( $args['source'] ) ? $args['source'] : '' ) && '' !== $theme && wp_get_theme( $theme )->exists() ) ? 'updates' : 'plugins';
			case 'theme.activate':
			case 'theme.delete':
				// Themes are code of the site like plugins and fall under the same right.
				return 'plugins';
			case 'login.token':
				return 'login';
			case 'embed.check':
			case 'security.share':
				return 'inventory';
			case 'settings.list':
			case 'settings.set':
			case 'settings.options':
			case 'settings.action':
			case 'settings.privacy':
				return 'settings';
			case 'staging.start':
			case 'staging.step':
			case 'staging.delete':
			case 'staging.publish':
				return 'staging';
			case 'pack.start':
			case 'pack.read':
			case 'pack.end':
				// Who may install and delete the code of the site may also fetch it.
				return 'plugins';
			case 'backup.start':
			case 'backup.step':
			case 'backup.read':
			case 'backup.done':
			case 'backup.cancel':
			case 'backup.list':
			case 'backup.want':
				return 'backup';
			case 'restore.start':
			case 'restore.put':
			case 'restore.apply':
			case 'restore.cancel':
			case 'move.start':
			case 'move.step':
				// A new address rewrites the content like a restore onto another site.
				return 'restore';
			case 'files.list':
			case 'files.read':
			case 'files.write':
			case 'files.delete':
			case 'files.mkdir':
				return 'files';
			case 'activity.read':
			case 'activity.diff':
				return 'activity';
		}
		$manage = LHC_Manage::commands();
		return isset( $manage[ $command ] ) ? $manage[ $command ] : null;
	}

	/**
	 * Executes a command.
	 *
	 * @param string $command Command name.
	 * @param array  $args    Arguments.
	 * @param string $actor   Person who triggered the command in Lighthouse.
	 * @return array|WP_Error Data for the answer.
	 */
	public static function touches_self( array $args ) {
		$self = plugin_basename( LHC_FILE );
		if ( isset( $args['file'] ) && $self === (string) $args['file'] ) {
			return true;
		}
		return isset( $args['slug'] ) && dirname( $self ) === (string) $args['slug'];
	}

	public static function primary_only( $command, array $args ) {
		if ( in_array( $command, array( 'protect.set', 'recovery.set', 'instances.approve', 'instances.remove', 'instances.caps', 'move.start', 'move.step' ), true ) ) {
			return true;
		}
		return 0 === strpos( $command, 'plugin.' ) && self::touches_self( $args );
	}

	public static function run( $command, array $args, $actor ) {
		return LHC_Events::during_command(
			function () use ( $command, $args, $actor ) {
				return self::run_command( $command, $args, $actor );
			}
		);
	}

	/**
	 * Runs a command.
	 *
	 * @param string $command Command.
	 * @param array  $args    Arguments.
	 * @param string $actor   Who started it in Lighthouse.
	 * @return array|WP_Error
	 */
	private static function run_command( $command, array $args, $actor ) {
		if ( isset( LHC_Manage::commands()[ $command ] ) ) {
			return LHC_Manage::run( $command, $args );
		}
		switch ( $command ) {
			case 'ping':
				return array( 'pong' => true );

			case 'activity.read':
				return LHC_Activity::read( $args );

			case 'activity.diff':
				return LHC_Activity::diff( $args );

			case 'report':
				if ( ! empty( $args['scan'] ) ) {
					LHC_Security::scan();
				}
				return LHC_Inventory::report( true );

			case 'plugin.install':
				$source = isset( $args['source'] ) ? $args['source'] : '';
				if ( 'repo' === $source ) {
					$result = LHC_Installer::install_from_repository( $args );
				} elseif ( 'wporg' === $source ) {
					$result = LHC_Installer::install_from_wporg( $args );
				} else {
					$result = new WP_Error( 'lhc_args', __( 'Unknown package source.', 'lighthouse-connector' ) );
				}
				return self::with_report( $result );

			case 'plugin.update':
				return self::with_report( LHC_Installer::update( $args ) );

			case 'theme.update':
				return self::with_report( LHC_Installer::update_theme( $args ) );

			case 'theme.install':
				return self::with_report( LHC_Installer::install_theme( $args ) );

			case 'theme.activate':
				return self::with_report( LHC_Installer::activate_theme( $args ) );

			case 'theme.delete':
				return self::with_report( LHC_Installer::delete_theme( $args ) );

			case 'translations.update':
				return self::with_report( LHC_Installer::update_translations() );

			case 'core.update':
				return self::core_update();

			case 'plugin.activate':
				$result = LHC_Installer::activate( isset( $args['file'] ) ? (string) $args['file'] : '' );
				return self::with_report( is_wp_error( $result ) ? $result : array( 'message' => __( 'Activated.', 'lighthouse-connector' ) ) );

			case 'plugin.deactivate':
				$result = LHC_Installer::deactivate( isset( $args['file'] ) ? (string) $args['file'] : '' );
				return self::with_report( is_wp_error( $result ) ? $result : array( 'message' => __( 'Deactivated.', 'lighthouse-connector' ) ) );

			case 'plugin.delete':
				$result = LHC_Installer::delete( isset( $args['file'] ) ? (string) $args['file'] : '' );
				return self::with_report( is_wp_error( $result ) ? $result : array( 'message' => __( 'Deleted.', 'lighthouse-connector' ) ) );

			case 'login.token':
				if ( ! empty( $args['embed'] ) && ! LHC_State::has_cap( 'embed' ) ) {
					return new WP_Error( 'lhc_forbidden', __( 'Embedding is not switched on for this site.', 'lighthouse-connector' ) );
				}
				if ( ! empty( $args['embed'] ) && ! LHC_Embed::secure() ) {
					return new WP_Error( 'lhc_forbidden', __( 'Embedding requires HTTPS on the site.', 'lighthouse-connector' ) );
				}
				return self::login_token( $actor, isset( $args['to'] ) ? (string) $args['to'] : '', ! empty( $args['embed'] ), $args );

			case 'embed.check':
				return LHC_Embed::diagnose();

			case 'security.share':
				return LHC_Shared::save( $args );

			case 'caps.set':
				return self::set_caps( $args );

			case 'settings.list':
				// The settings interface opens only here, inside a verified command.
				return LHC_Settings::during_command(
					function () use ( $args ) {
						return LHC_Settings::describe( $args );
					}
				);

			case 'settings.options':
				return LHC_Settings::during_command(
					function () use ( $args ) {
						return LHC_Settings::options( $args );
					}
				);

			case 'settings.set':
				return LHC_Settings::during_command(
					function () use ( $args ) {
						return LHC_Settings::apply( $args );
					}
				);

			case 'settings.action':
				return LHC_Settings::during_command(
					function () use ( $args ) {
						return LHC_Settings::run_action( $args );
					}
				);

			case 'settings.privacy':
				return LHC_Settings::during_command(
					function () use ( $args ) {
						return LHC_Settings::privacy_reports( $args );
					}
				);

			case 'staging.start':
				return LHC_Staging::start( $args, $actor );
			case 'staging.step':
				return LHC_Staging::step();
			case 'staging.delete':
				return LHC_Staging::delete();
			case 'staging.publish':
				return LHC_Staging::publish( $args );

			case 'pack.start':
				return LHC_Pack::start( $args );
			case 'pack.read':
				return LHC_Pack::read( $args );
			case 'pack.end':
				return LHC_Pack::end( $args );

			case 'backup.start':
				return LHC_Backup::start( $args );
			case 'backup.step':
				return LHC_Backup::step();
			case 'backup.read':
				return LHC_Backup::read( $args );
			case 'backup.done':
				return LHC_Backup::done( $args );
			case 'backup.cancel':
				return LHC_Backup::cancel();
			case 'backup.list':
				return LHC_Backup::listing( $args );
			case 'backup.want':
				return LHC_Backup::want( $args );

			case 'restore.start':
				return LHC_Restore::start( $args );
			case 'restore.put':
				return LHC_Restore::put( $args );
			case 'restore.apply':
				return LHC_Restore::apply( $args );
			case 'restore.cancel':
				return LHC_Restore::cancel();

			case 'move.start':
				return LHC_Move::start( $args );
			case 'move.step':
				return LHC_Move::step();

			case 'files.list':
				return LHC_Files::listing( $args );
			case 'files.read':
				return LHC_Files::read( $args );
			case 'files.write':
				return LHC_Files::write( $args );
			case 'files.delete':
				return LHC_Files::delete( $args );
			case 'files.mkdir':
				return LHC_Files::mkdir( $args );

			case 'unpair':
				LHC_State::unpair();
				return array( 'message' => __( 'Disconnected.', 'lighthouse-connector' ) );
			case 'instances.approve':
			case 'instances.remove':
			case 'instances.caps':
				return self::instances( $command, $args );

			case 'recovery.set':
				return LHC_Recovery::set( $args );

			case 'protect.set':
				LHC_Guard::set_protected( ! empty( $args['enabled'] ) );
				return array( 'message' => empty( $args['enabled'] ) ? __( 'Protection against deactivation switched off.', 'lighthouse-connector' ) : __( 'Protection against deactivation switched on.', 'lighthouse-connector' ) );

			case 'uninstall':
				if ( ! LHC_State::is_primary() && count( LHC_State::paired_slots() ) > 1 ) {
					// Another instance carries on with the connector: only this connection goes.
					$slot = LHC_State::slot();
					register_shutdown_function(
						function () use ( $slot ) {
							LHC_State::remove_slot( $slot, false );
						}
					);
					return array(
						'message' => __( 'The connection of this instance is being removed. The connector stays for the other instances of the site.', 'lighthouse-connector' ),
						'steps'   => array( __( 'The technical user of this connection is deleted', 'lighthouse-connector' ), __( 'Keys, log and queue of this connection are deleted', 'lighthouse-connector' ) ),
					);
				}
				return LHC_Guard::request_removal();

			case 'mode.set':
				$mode = isset( $args['mode'] ) ? (string) $args['mode'] : '';
				if ( ! in_array( $mode, array( 'push', 'pull' ), true ) ) {
					return new WP_Error( 'lhc_args', __( 'Unknown operating mode.', 'lighthouse-connector' ) );
				}
				LHC_Pull::set_mode( $mode );
				return array( 'message' => 'pull' === $mode ? __( 'From now on the site polls for commands itself.', 'lighthouse-connector' ) : __( 'From now on Lighthouse calls the site directly.', 'lighthouse-connector' ) );
		}
		return new WP_Error( 'lhc_unknown', __( 'Unknown command.', 'lighthouse-connector' ) );
	}

	/**
	 * Changes what Lighthouse may do on this site, unless the capabilities are locked here.
	 *
	 * @param array $args Arguments: capabilities, optionally hide_tech_user.
	 * @return array|WP_Error
	 */
	private static function set_caps( array $args ) {
		if ( LHC_State::caps_locked() ) {
			return new WP_Error( 'lhc_locked', LHC_State::is_primary() ? __( 'The permissions are locked on the site and can only be changed there.', 'lighthouse-connector' ) : __( 'The capabilities of this instance are fixed on the site and cannot be changed from here.', 'lighthouse-connector' ) );
		}
		if ( ! isset( $args['capabilities'] ) || ! is_array( $args['capabilities'] ) ) {
			return new WP_Error( 'lhc_args', __( 'No permissions were given.', 'lighthouse-connector' ) );
		}
		$before = LHC_State::caps();
		LHC_State::set_caps( array_map( 'strval', $args['capabilities'] ) );
		$after = LHC_State::caps();
		if ( isset( $args['hide_tech_user'] ) ) {
			LHC_State::update( array( 'hide_tech_user' => ! empty( $args['hide_tech_user'] ) ) );
		}
		if ( in_array( 'login', $after, true ) ) {
			LHC_Tech_User::ensure();
		} else {
			LHC_Tech_User::destroy_sessions();
		}
		$changes = array();
		foreach ( array_diff( $after, $before ) as $cap ) {
			$changes[] = '+' . $cap;
		}
		foreach ( array_diff( $before, $after ) as $cap ) {
			$changes[] = '-' . $cap;
		}
		return self::with_report(
			array(
				'message'      => $changes ? sprintf( __( 'Permissions changed: %s', 'lighthouse-connector' ), implode( ', ', $changes ) ) : __( 'Permissions unchanged.', 'lighthouse-connector' ),
				'capabilities' => $after,
			)
		);
	}

	/**
	 * Adds a fresh inventory to the result of a changing command, also when it failed,
	 * so Lighthouse always shows the real state of the site.
	 *
	 * @param array|WP_Error $result Result of the action.
	 * @return array|WP_Error
	 */
	private static function instances( $command, array $args ) {
		if ( ! LHC_State::g( 'approval_required' ) ) {
			return new WP_Error( 'lhc_forbidden', __( 'On this site, the administrator manages further instances in WordPress.', 'lighthouse-connector' ) );
		}
		$slot = isset( $args['id'] ) ? (int) $args['id'] : 0;
		if ( ! $slot || $slot === LHC_State::slot() || ! in_array( $slot, LHC_State::paired_slots(), true ) ) {
			return new WP_Error( 'lhc_missing', __( 'This connection does not exist on the site.', 'lighthouse-connector' ) );
		}
		$name = (string) LHC_State::state_of( $slot, 'instance_name' );
		if ( 'instances.approve' === $command ) {
			LHC_State::in_slot(
				$slot,
				function () {
					LHC_State::update( array( 'approved' => true ) );
					LHC_State::log( 'approve', '', true, __( 'Approved by the primary instance', 'lighthouse-connector' ) );
					LHC_Heartbeat::send();
				}
			);
			return self::with_report( array( 'message' => sprintf( __( 'Connection to “%s” approved.', 'lighthouse-connector' ), $name ) ) );
		}
		if ( 'instances.caps' === $command ) {
			// What a further instance may do on the site, set by the primary one. Locked, the
			// instance cannot change it itself.
			if ( ! isset( $args['capabilities'] ) || ! is_array( $args['capabilities'] ) ) {
				return new WP_Error( 'lhc_args', __( 'No permissions were given.', 'lighthouse-connector' ) );
			}
			$caps   = array_map( 'strval', $args['capabilities'] );
			$locked = ! empty( $args['locked'] );
			LHC_State::in_slot(
				$slot,
				function () use ( $caps, $locked ) {
					LHC_State::set_caps( $caps );
					LHC_State::update( array( 'caps_locked' => $locked ) );
					if ( LHC_State::has_cap( 'login' ) ) {
						LHC_Tech_User::ensure();
					} else {
						LHC_Tech_User::destroy_sessions();
					}
					LHC_State::log( 'caps', '', true, sprintf( $locked ? __( 'Permissions set by the primary instance: %s (locked)', 'lighthouse-connector' ) : __( 'Permissions set by the primary instance: %s', 'lighthouse-connector' ), implode( ', ', LHC_State::caps() ) ) );
					if ( LHC_State::is_approved() ) {
						LHC_Heartbeat::send();
					}
				}
			);
			return self::with_report( array( 'message' => sprintf( __( 'Permissions of “%s” set.', 'lighthouse-connector' ), $name ) ) );
		}
		LHC_State::remove_slot( $slot );
		return self::with_report( array( 'message' => sprintf( __( 'Connection to “%s” removed.', 'lighthouse-connector' ), $name ) ) );
	}

	private static function with_report( $result ) {
		$report = LHC_State::has_cap( 'inventory' ) ? LHC_Inventory::report( true ) : null;
		if ( is_wp_error( $result ) ) {
			$result->add_data( array( 'report' => $report ) );
			return $result;
		}
		$result['report'] = $report;
		return $result;
	}

	/**
	 * Updates WordPress. The files of WordPress change during this request, so the
	 * inventory is not rebuilt with a mix of old and new code; Lighthouse fetches
	 * a fresh report with its next request instead.
	 *
	 * @return array|WP_Error
	 */
	private static function core_update() {
		$result = LHC_Installer::update_core();
		if ( is_wp_error( $result ) ) {
			return self::with_report( $result );
		}
		$result['refresh'] = true;
		return $result;
	}

	/**
	 * Issues a one-time token that signs the person in with their own account.
	 *
	 * @param string $actor Person who asked for the access.
	 * @param string $to    Backend screen to open, see LHC_Rest::admin_target().
	 * @param bool   $embed Whether the session runs inside a frame of Lighthouse.
	 * @return array|WP_Error
	 */
	private static function login_token( $actor, $to = '', $embed = false, array $args = array() ) {
		$token = LHC_Crypto::token( 32 );
		set_transient(
			'lhc_lt_' . hash( 'sha256', $token ),
			array(
				'actor' => (string) $actor,
				'to'    => (string) $to,
				'embed' => (bool) $embed,
				'slot'  => LHC_State::slot(),
				'email' => isset( $args['as_email'] ) ? sanitize_email( (string) $args['as_email'] ) : '',
				'frame' => isset( $args['frame_origin'] ) ? LHC_Embed::clean_origin( (string) $args['frame_origin'] ) : '',
			),
			60
		);
		return array( 'token' => $token );
	}
}
