<?php
/**
 * Settings page.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Local administration of the connector: pairing, the capabilities granted to
 * Lighthouse, the technical user and the log of received commands. The technical
 * user itself cannot change anything here, so a session of Lighthouse cannot lift a local lock.
 */
class LHC_Admin {

	const SLUG = 'lighthouse-connector';

	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_action( 'admin_menu', array( __CLASS__, 'menu' ) );
		add_action( 'admin_post_lhc_pair', array( __CLASS__, 'action_pair' ) );
		add_action( 'admin_post_lhc_save', array( __CLASS__, 'action_save' ) );
		add_action( 'admin_post_lhc_unpair', array( __CLASS__, 'action_unpair' ) );
		add_action( 'admin_post_lhc_site', array( __CLASS__, 'action_site' ) );
		add_action( 'admin_post_lhc_security', array( __CLASS__, 'action_security' ) );
		add_action( 'admin_post_lhc_features', array( __CLASS__, 'action_features' ) );
		add_action( 'admin_post_lhc_remove', array( __CLASS__, 'action_remove' ) );
		add_action( 'admin_post_lhc_primary', array( __CLASS__, 'action_primary' ) );
		add_action( 'admin_post_lhc_approve', array( __CLASS__, 'action_approve' ) );
		add_action( 'admin_post_lhc_report', array( __CLASS__, 'action_report' ) );
		add_action( 'admin_post_lhc_poll', array( __CLASS__, 'action_poll' ) );
		add_action( 'admin_post_lhc_unlock', array( __CLASS__, 'action_unlock' ) );
		add_action( 'admin_post_lhc_headers_check', array( __CLASS__, 'action_headers_check' ) );
		add_action( 'admin_post_lhc_recover', array( __CLASS__, 'action_recover' ) );
		add_action( 'wp_ajax_lhc_color_mode', array( __CLASS__, 'ajax_color_mode' ) );
		add_action( 'wp_ajax_lhc_log', array( __CLASS__, 'ajax_log' ) );
		add_action( 'admin_enqueue_scripts', array( __CLASS__, 'assets' ) );
		add_filter( 'admin_body_class', array( __CLASS__, 'body_class' ) );
		add_filter( 'plugin_action_links_' . plugin_basename( LHC_FILE ), array( __CLASS__, 'action_links' ) );
		add_action( 'admin_head', array( __CLASS__, 'hide_menu' ) );
	}

	/**
	 * Whether the settings page is listed under "Settings".
	 *
	 * @return bool
	 */
	public static function menu_visible() {
		return (bool) LHC_State::g( 'show_menu' );
	}

	/**
	 * Takes the entry out of the menu when it is switched off. This runs after WordPress has
	 * checked access to the page, so the page itself stays reachable through the plugin list.
	 */
	public static function hide_menu() {
		if ( ! self::menu_visible() ) {
			remove_submenu_page( 'options-general.php', self::SLUG );
		}
	}

	/**
	 * Administrators who can receive the content of the technical user.
	 *
	 * @return array<string,string>
	 */
	public static function reassign_options() {
		$options = array( '0' => __( 'First administrator', 'lighthouse-connector' ) );
		$admins  = get_users(
			array(
				'role'    => 'administrator',
				'exclude' => LHC_Tech_User::ids(),
				'orderby' => 'display_name',
				'fields'  => array( 'ID', 'display_name', 'user_login' ),
			)
		);
		foreach ( $admins as $admin ) {
			$options[ (string) $admin->ID ] = $admin->display_name . ' (' . $admin->user_login . ')';
		}
		return $options;
	}

	/**
	 * Roles of the site with their names.
	 *
	 * @return array<string,string>
	 */
	public static function role_options() {
		$options = array();
		foreach ( wp_roles()->roles as $key => $role ) {
			$options[ (string) $key ] = translate_user_role( $role['name'] );
		}
		return $options;
	}

	/**
	 * Roles whose accounts the overview of users in Lighthouse lists; empty means all accounts.
	 * Roles that no longer exist are left out.
	 *
	 * @return string[]
	 */
	public static function overview_roles() {
		$roles = LHC_State::g( 'overview_roles' );
		return array_values( array_intersect( is_array( $roles ) ? array_map( 'strval', $roles ) : array(), array_keys( self::role_options() ) ) );
	}

	/**
	 * Checks a choice of roles for the overview of users.
	 *
	 * @param mixed $roles Role keys.
	 * @return string[]|WP_Error
	 */
	private static function clean_roles( $roles ) {
		if ( ! is_array( $roles ) ) {
			return new WP_Error( 'lhc_invalid', __( 'The roles are expected as a list.', 'lighthouse-connector' ) );
		}
		$known = self::role_options();
		$out   = array();
		foreach ( $roles as $role ) {
			$role = (string) $role;
			if ( ! isset( $known[ $role ] ) ) {
				return new WP_Error( 'lhc_invalid', sprintf( __( 'The role “%s” does not exist on the site.', 'lighthouse-connector' ), $role ) );
			}
			$out[] = $role;
		}
		return array_values( array_unique( $out ) );
	}

	/**
	 * Offers the settings of the connector to Lighthouse. Every instance reaches what belongs to
	 * its own connection. What belongs to the site as a whole (display, protective switches, the
	 * rules for further instances) is offered to the primary instance only. What an instance may
	 * do on the site (the capabilities) is not part of it; the command caps.set changes those.
	 *
	 * @param array  $providers Providers.
	 * @param string $api       Version of the settings interface for this request.
	 * @return array
	 */
	public static function provider( $providers, $api = '2.1' ) {
		$primary = LHC_State::is_primary();
		// From 2.4 on the privacy report goes out in its structure; before, it is a tab to read.
		$structured = version_compare( $api, '2.4', '>=' );
		$slot       = LHC_State::slot();
		$fields     = array();
		$section    = function ( $key, $label, $tab ) {
			return array(
				'key'   => $key,
				'label' => $label,
				'tab'   => $tab,
			);
		};
		$sections   = array();
		if ( $primary ) {
			$sections = array(
				$section( 'management', __( 'Site management', 'lighthouse-connector' ), 'access' ),
				$section( 'tech_user', __( 'Technical user', 'lighthouse-connector' ), 'access' ),
				$section( 'harden', __( 'Protective switches', 'lighthouse-connector' ), 'security' ),
				$section( 'exposed', __( 'Functions for visitors', 'lighthouse-connector' ), 'security' ),
				$section( 'headers', __( 'Security headers', 'lighthouse-connector' ), 'security' ),
				$section( 'proxy', __( 'Visitor address', 'lighthouse-connector' ), 'security' ),
				$section( 'functions', __( 'Functions of the backend', 'lighthouse-connector' ), 'features' ),
				$section( 'mails', __( 'E-mails of WordPress', 'lighthouse-connector' ), 'features' ),
				$section( 'display', __( 'Display', 'lighthouse-connector' ), 'display' ),
				$section( 'overview', __( 'User overview', 'lighthouse-connector' ), 'display' ),
				$section( 'log', __( 'Log', 'lighthouse-connector' ), 'retention' ),
				$section( 'activity', __( 'Activity', 'lighthouse-connector' ), 'retention' ),
			);
			$fields[] = array(
				'key'     => 'settings_locked',
				'label'   => __( 'Lock the connector settings in WordPress', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => 'management',
				'help'    => __( 'Pairing, permissions and switches can then only be changed from this instance.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'approval_required',
				'label'   => __( 'Manage further Lighthouse instances of this site', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => 'management',
				'help'    => __( 'A further instance serves the site only after approval in this instance. What it may do on the site is set here; it cannot raise this itself.', 'lighthouse-connector' ),
			);
		}
		$fields[] = array(
			'key'     => 'hide_tech_user',
			'label'   => __( 'Hide the technical user in the user list', 'lighthouse-connector' ),
			'type'    => 'bool',
			'section' => $primary ? 'tech_user' : __( 'Technical user', 'lighthouse-connector' ),
		);
		if ( $primary ) {
			$fields[] = array(
				'key'     => 'reassign_to',
				'label'   => __( 'On removal, hand content over to', 'lighthouse-connector' ),
				'type'    => 'select',
				'section' => 'tech_user',
				'options' => array( __CLASS__, 'reassign_options' ),
			);
			foreach ( LHC_Harden::switches() as $key => $switch ) {
				$fields[] = array(
					'key'     => 'harden_' . $key,
					'label'   => $switch['label'],
					'type'    => 'bool',
					'section' => 'harden',
					'help'    => $switch['help'],
				);
			}
			$fields = array_merge( $fields, LHC_Headers::fields( 'headers' ) );
			foreach ( LHC_Features::switches() as $key => $switch ) {
				$fields[] = array(
					'key'     => 'feature_' . $key,
					'label'   => $switch['label'],
					'type'    => 'bool',
					'section' => in_array( $key, LHC_Features::EXPOSED, true ) ? 'exposed' : ( in_array( $key, LHC_Features::FUNCTIONS, true ) ? 'functions' : 'mails' ),
					'help'    => $switch['help'],
				);
			}
			$fields[] = array(
				'key'     => 'rest_open',
				'label'   => __( 'Open to visitors nevertheless', 'lighthouse-connector' ),
				'type'    => 'multiselect',
				'section' => 'exposed',
				'options' => array( 'LHC_Rest_Map', 'namespace_options' ),
				'help'    => __( 'REST namespaces of plugins and themes that visitors may use although the REST API is for signed-in users only.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'trusted_proxies',
				'label'   => __( 'Trusted proxies', 'lighthouse-connector' ),
				'type'    => 'list',
				'section' => 'proxy',
				'rows'    => 3,
				'help'    => __( 'IP addresses or networks (CIDR) of the reverse proxies in front of the site, one per line. Only for requests from there does the address in X-Forwarded-For count as the visitor address, for all plugins. Empty: off.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'show_menu',
				'label'   => __( 'Show in the menu under “Settings”', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => 'display',
				'help'    => __( 'When hidden, the page stays reachable from the plugin list.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'show_updates',
				'label'   => __( 'Show updates from Lighthouse in the plugin list', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => 'display',
				'help'    => __( 'Plugins from the Lighthouse repository can then also be updated in WordPress.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'overview_roles',
				'label'   => __( 'Only accounts with these roles', 'lighthouse-connector' ),
				'type'    => 'multiselect',
				'section' => 'overview',
				'options' => array( __CLASS__, 'role_options' ),
				'help'    => __( 'Applies to the user overview in Lighthouse. Without a selection all accounts appear; the user list of the site always shows all.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'log_days',
				'label'   => __( 'Retention of the log (days)', 'lighthouse-connector' ),
				'type'    => 'number',
				'min'     => LHC_State::LOG_DAYS_MIN,
				'max'     => LHC_State::LOG_DAYS_MAX,
				'section' => 'log',
			);
			$fields[] = array(
				'key'     => 'log_forever',
				'label'   => __( 'Keep the log for good', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => 'log',
			);
			$fields[] = array(
				'key'     => 'activity_days',
				'label'   => __( 'Retention of the activity on the site (days)', 'lighthouse-connector' ),
				'type'    => 'number',
				'min'     => LHC_State::LOG_DAYS_MIN,
				'max'     => LHC_State::LOG_DAYS_MAX,
				'section' => 'activity',
				'help'    => __( 'Lighthouse fetches the entries soon after they were noted and keeps them for the period set there.', 'lighthouse-connector' ),
			);
			$fields[] = array(
				'key'     => 'activity_forever',
				'label'   => __( 'Keep the activity on the site for good', 'lighthouse-connector' ),
				'type'    => 'bool',
				'section' => 'activity',
			);
		}
		// The privacy report names every connected instance, so only the primary instance
		// receives it.
		$privacy                           = $primary && ! $structured ? LHC_Privacy::for_lighthouse() : array(
			'tabs'     => array(),
			'sections' => array(),
			'fields'   => array(),
		);
		$tabs                              = $primary ? array(
			'access'    => __( 'Access', 'lighthouse-connector' ),
			'security'  => __( 'Security', 'lighthouse-connector' ),
			'features'  => __( 'Functions', 'lighthouse-connector' ),
			'display'   => __( 'Display', 'lighthouse-connector' ),
			'retention' => __( 'Retention', 'lighthouse-connector' ),
		) + $privacy['tabs'] : array();
		$providers['lighthouse-connector'] = array(
			'title'    => 'WP Lighthouse Connector',
			'tabs'     => $tabs,
			'sections' => array_merge( $sections, $privacy['sections'] ),
			'fields'   => array_merge( $fields, $privacy['fields'] ),
			'privacy'  => $primary ? array( 'LHC_Privacy', 'report' ) : null,
			'get'      => function () use ( $primary, $slot, $structured ) {
				$values = array( 'hide_tech_user' => (bool) LHC_State::state_of( $slot, 'hide_tech_user' ) );
				if ( ! $primary ) {
					return $values;
				}
				// The report is built when it is read, so it follows a change made in the same request.
				if ( ! $structured ) {
					$report  = LHC_Privacy::for_lighthouse();
					$values += $report['values'];
				}
				foreach ( LHC_Features::keys() as $key ) {
					$values[ 'feature_' . $key ] = LHC_Features::is_on( $key );
				}
				foreach ( LHC_Harden::KEYS as $key ) {
					$values[ 'harden_' . $key ] = LHC_Harden::is_on( $key );
				}
				$values                   += LHC_Headers::values();
				$values['trusted_proxies'] = LHC_Proxy::entries();
				$values['overview_roles']  = self::overview_roles();
				$values['rest_open']       = LHC_Features::rest_open();
				$reassign = (string) (int) LHC_State::g( 'reassign_to' );
				return $values + array(
					'show_menu'         => self::menu_visible(),
					'show_updates'      => (bool) LHC_State::g( 'show_updates' ),
					// A recipient who is gone or no longer an administrator falls back to the first administrator.
					'reassign_to'       => array_key_exists( $reassign, self::reassign_options() ) ? $reassign : '0',
					'settings_locked'   => (bool) LHC_State::g( 'settings_locked' ),
					'approval_required' => (bool) LHC_State::g( 'approval_required' ),
					'log_days'          => 0 === LHC_State::log_days() ? (int) LHC_State::GLOBAL_DEFAULTS['log_days'] : LHC_State::log_days(),
					'log_forever'       => 0 === LHC_State::log_days(),
					'activity_days'     => 0 === LHC_Activity::days() ? (int) LHC_State::GLOBAL_DEFAULTS['activity_days'] : LHC_Activity::days(),
					'activity_forever'  => 0 === LHC_Activity::days(),
				);
			},
			'set'      => function ( $values ) use ( $primary, $slot ) {
				// Checked before anything is saved.
				$proxies = null;
				if ( $primary && array_key_exists( 'trusted_proxies', $values ) ) {
					$proxies = LHC_Proxy::validate( $values['trusted_proxies'] );
					if ( is_wp_error( $proxies ) ) {
						return $proxies;
					}
				}
				$overview = null;
				if ( $primary && array_key_exists( 'overview_roles', $values ) ) {
					$overview = self::clean_roles( $values['overview_roles'] );
					if ( is_wp_error( $overview ) ) {
						return $overview;
					}
				}
				if ( $primary ) {
					$checked = LHC_Headers::check_fields( $values );
					if ( is_wp_error( $checked ) ) {
						return $checked;
					}
				}
				if ( array_key_exists( 'hide_tech_user', $values ) ) {
					LHC_State::in_slot(
						$slot,
						function () use ( $values ) {
							LHC_State::update( array( 'hide_tech_user' => (bool) $values['hide_tech_user'] ) );
						}
					);
				}
				if ( $primary ) {
					$global = array();
					foreach ( array( 'show_menu', 'show_updates', 'settings_locked', 'approval_required' ) as $key ) {
						if ( array_key_exists( $key, $values ) ) {
							$global[ $key ] = (bool) $values[ $key ];
						}
					}
					if ( array_key_exists( 'reassign_to', $values ) ) {
						$global['reassign_to'] = absint( $values['reassign_to'] );
					}
					if ( null !== $overview ) {
						$global['overview_roles'] = $overview;
					}
					if ( array_key_exists( 'rest_open', $values ) ) {
						$global['rest_open'] = LHC_Features::clean_rest_open( $values['rest_open'] );
					}
					if ( array_key_exists( 'log_days', $values ) || array_key_exists( 'log_forever', $values ) ) {
						$forever            = array_key_exists( 'log_forever', $values ) ? ! empty( $values['log_forever'] ) : 0 === LHC_State::log_days();
						$global['log_days'] = LHC_State::clean_log_days( array_key_exists( 'log_days', $values ) ? $values['log_days'] : LHC_State::log_days(), $forever );
					}
					if ( array_key_exists( 'activity_days', $values ) || array_key_exists( 'activity_forever', $values ) ) {
						$forever                 = array_key_exists( 'activity_forever', $values ) ? ! empty( $values['activity_forever'] ) : 0 === LHC_Activity::days();
						$global['activity_days'] = self::clean_activity_days( array_key_exists( 'activity_days', $values ) ? $values['activity_days'] : LHC_Activity::days(), $forever );
					}
					if ( $global ) {
						LHC_State::set_g( $global );
					}
					if ( isset( $global['log_days'] ) || isset( $global['activity_days'] ) ) {
						LHC_State::prune_logs();
						LHC_Embed::prune_log();
					}
					$harden = array();
					foreach ( LHC_Harden::KEYS as $key ) {
						if ( array_key_exists( 'harden_' . $key, $values ) ) {
							$harden[ $key ] = (bool) $values[ 'harden_' . $key ];
						}
					}
					if ( $harden ) {
						LHC_Harden::set( $harden );
					}
					$features = array();
					foreach ( LHC_Features::keys() as $key ) {
						if ( array_key_exists( 'feature_' . $key, $values ) ) {
							$features[ $key ] = (bool) $values[ 'feature_' . $key ];
						}
					}
					if ( $features ) {
						LHC_Features::set( $features );
					}
					if ( null !== $proxies ) {
						LHC_Proxy::save( $proxies );
					}
					LHC_Headers::save_fields( $values );
				}
				LHC_Heartbeat::soon();
				return true;
			},
		);
		return $providers;
	}

	/**
	 * Adds the settings page.
	 */
	public static function menu() {
		add_options_page( 'WP Lighthouse', 'WP Lighthouse', 'manage_options', self::SLUG, array( __CLASS__, 'render' ) );
	}

	/**
	 * Adds a settings link to the plugin list.
	 *
	 * @param string[] $links Existing links.
	 * @return string[]
	 */
	public static function action_links( $links ) {
		array_unshift( $links, '<a href="' . esc_url( self::url() ) . '">' . esc_html__( 'Settings', 'lighthouse-connector' ) . '</a>' );
		return $links;
	}

	/**
	 * Address of the settings page.
	 *
	 * @param array $args Extra query arguments.
	 * @return string
	 */
	private static function url( array $args = array() ) {
		return add_query_arg( array_merge( array( 'page' => self::SLUG ), $args ), admin_url( 'options-general.php' ) );
	}

	/**
	 * Whether the current user may change connector settings. A technical user never may: a
	 * backend session opened from Lighthouse does not reach the connections.
	 *
	 * @return bool
	 */
	private static function can_edit() {
		return current_user_can( 'manage_options' ) && ! LHC_Tech_User::is( get_current_user_id() );
	}

	/**
	 * Verifies permission and nonce of a form submission.
	 *
	 * @param string $action  Nonce action.
	 * @param bool   $changes Whether the action changes settings; those stop while the settings are locked.
	 */
	private static function guard( $action, $changes = true ) {
		if ( ! self::can_edit() ) {
			if ( self::is_ajax() ) {
				wp_send_json(
					array(
						'ok'      => false,
						'message' => __( 'You do not have permission to do this.', 'lighthouse-connector' ),
					),
					403
				);
			}
			wp_die( esc_html__( 'You do not have permission to do this.', 'lighthouse-connector' ), 403 );
		}
		if ( self::is_ajax() && ! wp_verify_nonce( isset( $_POST['_wpnonce'] ) ? sanitize_key( wp_unslash( $_POST['_wpnonce'] ) ) : '', $action ) ) {
			wp_send_json(
				array(
					'ok'      => false,
					'message' => __( 'The page has expired. Please reload it.', 'lighthouse-connector' ),
				),
				403
			);
		}
		check_admin_referer( $action );
		if ( $changes && LHC_State::settings_locked() ) {
			self::back( 'error', __( 'The settings are locked and are changed in the primary instance.', 'lighthouse-connector' ) );
		}
	}

	/**
	 * Slot a form was sent for; it has to exist.
	 *
	 * @return int
	 */
	private static function posted_slot() {
		// phpcs:ignore WordPress.Security.NonceVerification.Missing -- verified by guard() before.
		$slot = isset( $_POST['lhc_slot'] ) ? absint( $_POST['lhc_slot'] ) : LHC_State::slot();
		if ( ! in_array( $slot, LHC_State::slots(), true ) ) {
			self::back( 'error', __( 'This connection no longer exists.', 'lighthouse-connector' ) );
		}
		return $slot;
	}

	/**
	 * Whether a form was sent by the script of the page, which expects an answer instead of a
	 * new page.
	 *
	 * @return bool
	 */
	private static function is_ajax() {
		// phpcs:ignore WordPress.Security.NonceVerification.Missing -- only selects the form of the answer.
		return ! empty( $_POST['lhc_ajax'] );
	}

	/**
	 * Redirects back to the settings page with a notice.
	 *
	 * @param string $type    Either "ok" or "error".
	 * @param string $message Notice text.
	 * @param string $tab     Tab to open.
	 */
	private static function back( $type, $message, $tab = '', $reload = false ) {
		if ( self::is_ajax() ) {
			wp_send_json(
				array(
					'ok'      => 'ok' === $type,
					'message' => $message,
					'reload'  => (bool) $reload,
				)
			);
		}
		set_transient( 'lhc_notice_' . get_current_user_id(), array( $type, $message ), 60 );
		// phpcs:ignore WordPress.Security.NonceVerification.Missing -- only names the tab to return to.
		$tab = '' !== $tab ? $tab : ( isset( $_POST['lhc_tab'] ) ? sanitize_key( wp_unslash( $_POST['lhc_tab'] ) ) : '' );
		wp_safe_redirect( self::url( '' !== $tab ? array( 'tab' => $tab ) : array() ) );
		exit;
	}

	/**
	 * Handles the pairing form.
	 */
	public static function action_pair() {
		self::guard( 'lhc_pair' );
		if ( lhc_is_disabled() ) {
			self::back( 'error', __( 'The connector is switched off on this site.', 'lighthouse-connector' ) );
		}
		// phpcs:ignore WordPress.Security.ValidatedSanitizedInput.InputNotSanitized -- validated by the decoder.
		$package = isset( $_POST['lhc_package'] ) ? (string) wp_unslash( $_POST['lhc_package'] ) : '';
		$decoded = LHC_Pairing::decode( $package );
		$result  = LHC_Pairing::pair( $package );
		if ( is_wp_error( $result ) ) {
			self::back( 'error', $result->get_error_message() );
		}
		$tab = '';
		foreach ( LHC_State::paired_slots() as $slot ) {
			if ( is_array( $decoded ) && (string) LHC_State::state_of( $slot, 'instance_id' ) === (string) $decoded['instance'] ) {
				$tab = 'c' . $slot;
			}
		}
		self::back( 'ok', __( 'Pairing done. Please compare the fingerprint in Lighthouse and confirm the pairing there.', 'lighthouse-connector' ), $tab );
	}

	/**
	 * Saves what one instance may do on the site.
	 */
	public static function action_save() {
		self::guard( 'lhc_save' );
		$slot = self::posted_slot();
		$caps = isset( $_POST['lhc_caps'] ) && is_array( $_POST['lhc_caps'] ) ? array_map( 'sanitize_key', wp_unslash( $_POST['lhc_caps'] ) ) : array();
		$hide = ! empty( $_POST['lhc_hide_user'] );
		$lock = ! empty( $_POST['lhc_caps_locked'] );
		LHC_State::in_slot(
			$slot,
			function () use ( $caps, $hide, $lock ) {
				LHC_State::set_caps( $caps );
				LHC_State::update(
					array(
						'hide_tech_user' => $hide,
						'caps_locked'    => $lock,
					)
				);
				if ( in_array( 'login', $caps, true ) ) {
					LHC_Tech_User::ensure();
				} else {
					LHC_Tech_User::destroy_sessions();
				}
				LHC_State::log( 'settings', wp_get_current_user()->user_login, true, __( 'Permissions changed locally', 'lighthouse-connector' ) );
			}
		);
		LHC_Heartbeat::soon();
		self::back( 'ok', __( 'Saved.', 'lighthouse-connector' ) );
	}

	/**
	 * Saves the settings of the site as a whole.
	 */
	public static function action_site() {
		self::guard( 'lhc_site' );
		// Each tab sends its own part; without a part everything is taken from the form.
		$part   = isset( $_POST['lhc_part'] ) ? sanitize_key( wp_unslash( $_POST['lhc_part'] ) ) : '';
		$all    = ! in_array( $part, array( 'access', 'display', 'retention' ), true );
		$before = array(
			'settings_locked'   => (bool) LHC_State::g( 'settings_locked' ),
			'approval_required' => (bool) LHC_State::g( 'approval_required' ),
			'show_menu'         => self::menu_visible(),
		);
		$values = array();
		if ( $all || 'access' === $part ) {
			$values['reassign_to']       = isset( $_POST['lhc_reassign'] ) ? absint( $_POST['lhc_reassign'] ) : 0;
			$values['approval_required'] = ! empty( $_POST['lhc_approval'] );
			$values['settings_locked']   = ! empty( $_POST['lhc_lock'] ) && LHC_State::primary();
		}
		if ( $all || 'display' === $part ) {
			$values['show_menu']      = ! empty( $_POST['lhc_show_menu'] );
			$values['show_updates']   = ! empty( $_POST['lhc_show_updates'] );
			$values['overview_roles'] = array_values( array_intersect( isset( $_POST['lhc_overview_roles'] ) && is_array( $_POST['lhc_overview_roles'] ) ? array_map( 'sanitize_key', wp_unslash( $_POST['lhc_overview_roles'] ) ) : array(), array_keys( self::role_options() ) ) );
		}
		if ( $all || 'retention' === $part ) {
			$values['log_days']      = LHC_State::clean_log_days( isset( $_POST['lhc_log_days'] ) ? absint( $_POST['lhc_log_days'] ) : LHC_State::log_days(), ! empty( $_POST['lhc_log_forever'] ) );
			$values['activity_days'] = self::clean_activity_days( isset( $_POST['lhc_activity_days'] ) ? absint( $_POST['lhc_activity_days'] ) : LHC_Activity::days(), ! empty( $_POST['lhc_activity_forever'] ) );
		}
		LHC_State::set_g( $values );
		if ( isset( $values['log_days'] ) || isset( $values['activity_days'] ) ) {
			LHC_State::prune_logs();
			LHC_Embed::prune_log();
		}
		LHC_State::log( 'settings', wp_get_current_user()->user_login, true, __( 'Site settings changed locally', 'lighthouse-connector' ) );
		LHC_Heartbeat::soon();
		// What changes the rest of the page (read-only, notices, the menu) shows after a reload.
		$reload = false;
		foreach ( $before as $key => $value ) {
			if ( isset( $values[ $key ] ) && $values[ $key ] !== $value ) {
				$reload = true;
			}
		}
		self::back( 'ok', LHC_State::settings_locked() ? __( 'Saved. The settings are now locked and are changed in the primary instance.', 'lighthouse-connector' ) : __( 'Saved.', 'lighthouse-connector' ), '', $reload );
	}

	/**
	 * Saves the security settings of the site: the protective switches and the trusted proxies.
	 */
	public static function action_security() {
		self::guard( 'lhc_security' );
		$proxies = LHC_Proxy::validate( isset( $_POST['lhc_proxies'] ) ? preg_split( '/\r\n|\r|\n/', (string) wp_unslash( $_POST['lhc_proxies'] ) ) : array() );
		if ( is_wp_error( $proxies ) ) {
			self::back( 'error', $proxies->get_error_message() );
		}
		$harden  = array();
		$checked = isset( $_POST['lhc_harden'] ) && is_array( $_POST['lhc_harden'] ) ? array_map( 'sanitize_key', wp_unslash( $_POST['lhc_harden'] ) ) : array();
		foreach ( LHC_Harden::KEYS as $key ) {
			$harden[ $key ] = in_array( $key, $checked, true );
		}
		$on      = isset( $_POST['lhc_headers'] ) && is_array( $_POST['lhc_headers'] ) ? array_map( 'sanitize_key', wp_unslash( $_POST['lhc_headers'] ) ) : array();
		$headers = array(
			'hsts_subdomains' => ! empty( $_POST['lhc_headers_hsts_subdomains'] ),
		);
		foreach ( array_keys( LHC_Headers::NAMES ) as $key ) {
			$headers[ $key ] = in_array( $key, $on, true );
		}
		foreach ( array( 'hsts_age', 'frame_value', 'method' ) as $key ) {
			if ( isset( $_POST[ 'lhc_headers_' . $key ] ) ) {
				$headers[ $key ] = sanitize_text_field( wp_unslash( $_POST[ 'lhc_headers_' . $key ] ) );
			}
		}
		$valid = LHC_Headers::check_fields(
			array(
				'headers_hsts_age'    => isset( $headers['hsts_age'] ) ? $headers['hsts_age'] : '31536000',
				'headers_frame_value' => isset( $headers['frame_value'] ) ? $headers['frame_value'] : 'SAMEORIGIN',
				'headers_method'      => isset( $headers['method'] ) ? $headers['method'] : 'auto',
			)
		);
		if ( is_wp_error( $valid ) ) {
			self::back( 'error', $valid->get_error_message() );
		}
		$exposed = isset( $_POST['lhc_exposed'] ) && is_array( $_POST['lhc_exposed'] ) ? array_map( 'sanitize_key', wp_unslash( $_POST['lhc_exposed'] ) ) : array();
		$closed  = array();
		foreach ( LHC_Features::EXPOSED as $key ) {
			$closed[ $key ] = in_array( $key, $exposed, true );
		}
		LHC_Harden::set( $harden );
		LHC_Features::set( $closed );
		LHC_State::set_g( array( 'rest_open' => LHC_Features::clean_rest_open( isset( $_POST['lhc_rest_open'] ) && is_array( $_POST['lhc_rest_open'] ) ? array_map( 'sanitize_text_field', wp_unslash( $_POST['lhc_rest_open'] ) ) : array() ) ) );
		LHC_Proxy::save( $proxies );
		LHC_Headers::set( $headers );
		LHC_State::log( 'settings', wp_get_current_user()->user_login, true, __( 'Site security changed locally', 'lighthouse-connector' ) );
		LHC_Heartbeat::soon();
		self::back( 'ok', __( 'Saved.', 'lighthouse-connector' ) );
	}

	/**
	 * Sets the security headers up anew and checks them, without changing the settings.
	 */
	public static function action_headers_check() {
		self::guard( 'lhc_headers_check' );
		$result = LHC_Headers::recheck();
		LHC_Heartbeat::soon();
		self::back( 'ok', $result['message'] );
	}

	/**
	 * Ends the pairing with one instance.
	 */
	public static function action_unpair() {
		self::guard( 'lhc_unpair' );
		$slot = self::posted_slot();
		$name = (string) LHC_State::state_of( $slot, 'instance_name' );
		if ( ! empty( $_POST['lhc_delete_user'] ) ) {
			LHC_State::remove_slot( $slot );
			self::back( 'ok', sprintf( __( 'The connection to “%s” was removed.', 'lighthouse-connector' ), $name ), LHC_State::slots() ? 'c' . LHC_State::slot() : 'new' );
		}
		LHC_State::in_slot(
			$slot,
			function () {
				LHC_Heartbeat::goodbye( 'unpaired' );
				LHC_State::unpair();
				LHC_State::log( 'unpair', wp_get_current_user()->user_login, true, __( 'Connection disconnected locally', 'lighthouse-connector' ) );
			}
		);
		self::back( 'ok', sprintf( __( 'The connection to “%s” was disconnected.', 'lighthouse-connector' ), $name ) );
	}

	/**
	 * Removes what is left of an ended pairing.
	 */
	public static function action_remove() {
		self::guard( 'lhc_remove' );
		$slot = self::posted_slot();
		LHC_State::remove_slot( $slot );
		self::back( 'ok', __( 'The entry was removed.', 'lighthouse-connector' ), LHC_State::slots() ? 'c' . LHC_State::slot() : 'new' );
	}

	/**
	 * Makes an instance the primary one.
	 */
	public static function action_primary() {
		self::guard( 'lhc_primary' );
		$slot = self::posted_slot();
		if ( ! LHC_State::set_primary( $slot ) ) {
			self::back( 'error', __( 'Only a connected instance can be the primary instance.', 'lighthouse-connector' ) );
		}
		LHC_State::in_slot(
			$slot,
			function () {
				LHC_State::update( array( 'approved' => true ) );
				LHC_State::log( 'settings', wp_get_current_user()->user_login, true, __( 'Made the primary instance', 'lighthouse-connector' ) );
			}
		);
		LHC_Heartbeat::soon();
		self::back( 'ok', sprintf( __( '“%s” is now the primary instance.', 'lighthouse-connector' ), (string) LHC_State::state_of( $slot, 'instance_name' ) ) );
	}

	/**
	 * Lets a further instance act without waiting for the primary one.
	 */
	public static function action_approve() {
		self::guard( 'lhc_approve' );
		$slot = self::posted_slot();
		LHC_State::in_slot(
			$slot,
			function () {
				LHC_State::update( array( 'approved' => true ) );
				LHC_State::log( 'approve', wp_get_current_user()->user_login, true, __( 'Approved locally', 'lighthouse-connector' ) );
				LHC_Heartbeat::send();
			}
		);
		LHC_Heartbeat::soon();
		self::back( 'ok', __( 'The connection is approved.', 'lighthouse-connector' ) );
	}

	/**
	 * Sends a report to Lighthouse right away.
	 */
	public static function action_report() {
		self::guard( 'lhc_report', false );
		$result = LHC_State::in_slot( self::posted_slot(), array( 'LHC_Heartbeat', 'send' ) );
		if ( is_wp_error( $result ) ) {
			self::back( 'error', $result->get_error_message() );
		}
		self::back( 'ok', __( 'Report sent.', 'lighthouse-connector' ) );
	}

	/**
	 * Asks Lighthouse for work right away (pull mode).
	 */
	public static function action_poll() {
		self::guard( 'lhc_poll', false );
		$result = LHC_State::in_slot( self::posted_slot(), array( 'LHC_Pull', 'run' ) );
		if ( ! $result['ok'] ) {
			self::back( 'error', $result['message'] );
		}
		self::back( 'ok', 0 === $result['commands'] ? __( 'Polled. No commands.', 'lighthouse-connector' ) : sprintf( __( 'Polled. %d commands carried out.', 'lighthouse-connector' ), $result['commands'] ) );
	}

	/**
	 * Opens the release window with a code from Lighthouse.
	 */
	public static function action_unlock() {
		self::guard( 'lhc_unlock', false );
		$result = LHC_Guard::unlock( isset( $_POST['lhc_code'] ) ? sanitize_text_field( wp_unslash( $_POST['lhc_code'] ) ) : '' );
		if ( is_wp_error( $result ) ) {
			self::back( 'error', $result->get_error_message() );
		}
		self::back( 'ok', __( 'Deactivating and deleting are allowed for 15 minutes.', 'lighthouse-connector' ) );
	}

	/**
	 * Lifts settings lock and protection against deactivation with the recovery key.
	 */
	public static function action_recover() {
		self::guard( 'lhc_recover', false );
		// phpcs:ignore WordPress.Security.NonceVerification.Missing -- checked in guard().
		$key    = isset( $_POST['lhc_recovery_key'] ) ? sanitize_text_field( wp_unslash( $_POST['lhc_recovery_key'] ) ) : '';
		$result = LHC_Recovery::unlock( $key, wp_get_current_user()->user_login );
		if ( is_wp_error( $result ) ) {
			self::back( 'error', $result->get_error_message(), 'access' );
		}
		self::back( 'ok', __( 'Unlocked. The settings can be changed here, and the connector can be deactivated and deleted.', 'lighthouse-connector' ), 'access' );
	}


	/**
	 * User meta that holds the display mode of the backend pages. Other plugins that use the same
	 * key share the choice.
	 */
	const MODE_META = 'ns_ui_color_mode';

	/**
	 * Display mode of the current user: auto, light or dark.
	 *
	 * @return string
	 */
	public static function color_mode() {
		$mode = (string) get_user_meta( get_current_user_id(), self::MODE_META, true );
		return in_array( $mode, array( 'auto', 'light', 'dark' ), true ) ? $mode : 'auto';
	}

	/**
	 * Stores the display mode of the current user.
	 */
	public static function ajax_color_mode() {
		check_ajax_referer( 'lhc_color_mode' );
		// phpcs:ignore WordPress.Security.NonceVerification.Missing -- verified above.
		$mode = isset( $_POST['mode'] ) ? sanitize_key( wp_unslash( $_POST['mode'] ) ) : '';
		if ( ! is_user_logged_in() || ! in_array( $mode, array( 'auto', 'light', 'dark' ), true ) ) {
			wp_send_json_error( null, 400 );
		}
		update_user_meta( get_current_user_id(), self::MODE_META, $mode );
		wp_send_json_success();
	}

	/**
	 * One page of the log of a connection, filtered and sorted.
	 */
	public static function ajax_log() {
		check_ajax_referer( 'lhc_log' );
		if ( ! current_user_can( 'manage_options' ) ) {
			wp_send_json_error( null, 403 );
		}
		// phpcs:disable WordPress.Security.NonceVerification.Missing -- verified above.
		$slot = isset( $_POST['slot'] ) ? absint( $_POST['slot'] ) : 0;
		$page = isset( $_POST['page'] ) ? max( 1, absint( $_POST['page'] ) ) : 1;
		$q    = isset( $_POST['q'] ) ? mb_strtolower( sanitize_text_field( wp_unslash( $_POST['q'] ) ) ) : '';
		$sort = isset( $_POST['sort'] ) ? sanitize_key( wp_unslash( $_POST['sort'] ) ) : 't';
		$dir  = isset( $_POST['dir'] ) && 'asc' === $_POST['dir'] ? 'asc' : 'desc';
		// phpcs:enable WordPress.Security.NonceVerification.Missing
		if ( ! in_array( $slot, LHC_State::slots(), true ) ) {
			wp_send_json_error( null, 404 );
		}
		$log  = (array) LHC_State::in_slot( $slot, array( 'LHC_State', 'get_log' ) );
		$rows = array();
		foreach ( $log as $entry ) {
			$row = array(
				't'    => (int) $entry['t'],
				'time' => wp_date( 'd.m.Y H:i:s', (int) $entry['t'] ),
				'cmd'  => (string) $entry['cmd'],
				'by'   => (string) $entry['by'],
				'ok'   => ! empty( $entry['ok'] ),
				'msg'  => (string) $entry['msg'],
			);
			if ( '' !== $q && false === mb_strpos( mb_strtolower( $row['time'] . ' ' . $row['cmd'] . ' ' . $row['by'] . ' ' . $row['msg'] ), $q ) ) {
				continue;
			}
			$rows[] = $row;
		}
		$sort = in_array( $sort, array( 't', 'cmd', 'by', 'ok', 'msg' ), true ) ? $sort : 't';
		usort(
			$rows,
			function ( $a, $b ) use ( $sort, $dir ) {
				$cmp = is_string( $a[ $sort ] ) ? strcasecmp( $a[ $sort ], $b[ $sort ] ) : ( $a[ $sort ] <=> $b[ $sort ] );
				if ( 0 === $cmp ) {
					$cmp = $a['t'] <=> $b['t'];
				}
				return 'asc' === $dir ? $cmp : -$cmp;
			}
		);
		$per   = 25;
		$count = count( $rows );
		$pages = max( 1, (int) ceil( $count / $per ) );
		$page  = min( $page, $pages );
		wp_send_json_success(
			array(
				'rows'       => array_values( array_slice( $rows, ( $page - 1 ) * $per, $per ) ),
				'page'       => $page,
				'pages'      => $pages,
				/* translators: %d: number of entries */
				'count_text' => sprintf( _n( '%d entry', '%d entries', $count, 'lighthouse-connector' ), $count ),
				/* translators: 1: page, 2: number of pages */
				'page_text'  => sprintf( __( 'Page %1$d of %2$d', 'lighthouse-connector' ), $page, $pages ),
			)
		);
	}

	/**
	 * Marks the body of the settings page, so the page takes the whole content area.
	 *
	 * @param string $classes Classes of the body.
	 * @return string
	 */
	public static function body_class( $classes ) {
		$screen = function_exists( 'get_current_screen' ) ? get_current_screen() : null;
		if ( $screen && 'settings_page_' . self::SLUG === $screen->id ) {
			$classes .= ' lhc-page';
		}
		return $classes;
	}

	/**
	 * Loads styles and script of the page, on this page only.
	 *
	 * @param string $hook Page hook.
	 */
	public static function assets( $hook ) {
		if ( 'settings_page_' . self::SLUG !== $hook ) {
			return;
		}
		wp_enqueue_style( 'lhc-admin', plugins_url( 'assets/admin.css', LHC_FILE ), array(), LHC_VERSION );
		wp_enqueue_script( 'lhc-admin', plugins_url( 'assets/admin.js', LHC_FILE ), array(), LHC_VERSION, true );
		wp_localize_script(
			'lhc-admin',
			'lhcAdmin',
			array(
				'ajax'   => admin_url( 'admin-ajax.php' ),
				'post'   => admin_url( 'admin-post.php' ),
				'nonces' => array(
					'mode' => wp_create_nonce( 'lhc_color_mode' ),
					'log'  => wp_create_nonce( 'lhc_log' ),
				),
				'text'   => array(
					'saved'      => __( 'Saved.', 'lighthouse-connector' ),
					'failed'     => __( 'Saving failed.', 'lighthouse-connector' ),
					'unsaved'    => __( 'Unsaved changes', 'lighthouse-connector' ),
					'confirm'    => __( 'Confirm', 'lighthouse-connector' ),
					'remove'     => __( 'Remove', 'lighthouse-connector' ),
					'no_match'   => __( 'No matches', 'lighthouse-connector' ),
					'no_entries' => __( 'No entries yet', 'lighthouse-connector' ),
					'error'      => __( 'Error', 'lighthouse-connector' ),
					'more'       => __( 'More', 'lighthouse-connector' ),
					'dots'       => '…',
					'all_tabs'   => __( 'All tabs', 'lighthouse-connector' ),
				),
			)
		);
	}

	/**
	 * Opening tag of a form that posts to an action of this page.
	 *
	 * @param string $action  Action and nonce name.
	 * @param string $tab     Tab to return to.
	 * @param int    $slot    Connection the form belongs to, 0 for none.
	 * @param array  $options id: form ID and saving without reload; confirm: question asked first; danger: the action removes something.
	 */
	private static function form_open( $action, $tab, $slot = 0, array $options = array() ) {
		$attrs = '';
		if ( ! empty( $options['id'] ) ) {
			$attrs .= ' id="' . esc_attr( $options['id'] ) . '" data-lhc-ajax';
		}
		if ( ! empty( $options['confirm'] ) ) {
			$attrs .= ' data-lhc-confirm="' . esc_attr( $options['confirm'] ) . '"';
		}
		if ( ! empty( $options['danger'] ) ) {
			$attrs .= ' data-lhc-danger';
		}
		// phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- every attribute is escaped above.
		echo '<form method="post" action="' . esc_url( admin_url( 'admin-post.php' ) ) . '"' . $attrs . '>';
		echo '<input type="hidden" name="action" value="' . esc_attr( $action ) . '">';
		echo '<input type="hidden" name="lhc_tab" value="' . esc_attr( $tab ) . '">';
		if ( $slot ) {
			echo '<input type="hidden" name="lhc_slot" value="' . (int) $slot . '">';
		}
		wp_nonce_field( $action );
	}

	/**
	 * A submit button of the page.
	 *
	 * @param string $label Label.
	 * @param string $kind  primary, danger or empty.
	 * @param string $id    ID, empty for none.
	 */
	private static function button( $label, $kind = '', $id = '' ) {
		printf( '<button type="submit" class="lhc-btn%s"%s>%s</button>', '' !== $kind ? ' ' . esc_attr( $kind ) : '', '' !== $id ? ' id="' . esc_attr( $id ) . '"' : '', esc_html( $label ) );
	}

	/**
	 * The bar above the settings of a tab: its title and the save actions of its form. The page
	 * shows the save actions of the tab in view in its head.
	 *
	 * @param string $title    Title.
	 * @param string $form     ID of the form the buttons belong to.
	 * @param bool   $editable Whether the form can be saved.
	 * @param string $save_id  ID of the save button.
	 */
	private static function bar( $title, $form, $editable, $save_id ) {
		echo '<div class="lhc-bar"><h2>' . esc_html( $title ) . '</h2>';
		if ( $editable ) {
			printf( '<button type="button" class="lhc-btn" form="%s" data-lhc-reset disabled>%s</button>', esc_attr( $form ), esc_html__( 'Discard', 'lighthouse-connector' ) );
			printf( '<button type="submit" class="lhc-btn primary" form="%s" id="%s" data-lhc-save disabled>%s</button>', esc_attr( $form ), esc_attr( $save_id ), esc_html__( 'Save changes', 'lighthouse-connector' ) );
		}
		echo '</div>';
	}

	/**
	 * A switch with its label and an optional line below.
	 *
	 * @param string $name    Field name.
	 * @param bool   $checked Whether it is on.
	 * @param string $label   Label.
	 * @param string $help    Line below, empty for none.
	 * @param array  $extra   value: submitted value; disabled; id.
	 */
	private static function switch_row( $name, $checked, $label, $help = '', array $extra = array() ) {
		printf(
			'<label class="lhc-switch"><input type="checkbox" role="switch" name="%s" value="%s"%s%s%s><span class="lhc-label">%s</span>%s</label>',
			esc_attr( $name ),
			esc_attr( isset( $extra['value'] ) ? $extra['value'] : '1' ),
			checked( $checked, true, false ),
			! empty( $extra['disabled'] ) ? ' disabled' : '',
			! empty( $extra['id'] ) ? ' id="' . esc_attr( $extra['id'] ) . '"' : '',
			esc_html( $label ),
			'' !== $help ? '<small>' . esc_html( $help ) . '</small>' : ''
		);
	}

	/**
	 * Tabs of the page: one per connection, one for a new connection, then the settings of the
	 * site by topic, the retention and the privacy report.
	 *
	 * @return array<string,array{label:string,badge:string,kind?:string}>
	 */
	private static function tabs() {
		$tabs    = array();
		$primary = LHC_State::primary();
		foreach ( LHC_State::slots() as $slot ) {
			$state = LHC_State::state_of( $slot );
			$name  = ! empty( $state['instance_name'] ) ? (string) $state['instance_name'] : 'Lighthouse';
			$badge = '';
			$kind  = '';
			if ( empty( $state['paired'] ) ) {
				$badge = __( 'disconnected', 'lighthouse-connector' );
				$kind  = 'off';
			} elseif ( $slot === $primary && count( LHC_State::slots() ) > 1 ) {
				$badge = __( 'Primary instance', 'lighthouse-connector' );
			} elseif ( isset( $state['approved'] ) && ! $state['approved'] ) {
				$badge = __( 'waiting', 'lighthouse-connector' );
				$kind  = 'warn';
			}
			$tabs[ 'c' . $slot ] = array(
				'label' => $name,
				'badge' => $badge,
				'kind'  => $kind,
			);
		}
		$tabs['new'] = array(
			'label' => $tabs ? __( 'Connect another instance', 'lighthouse-connector' ) : __( 'Connect', 'lighthouse-connector' ),
			'badge' => '',
		);
		foreach ( array(
			'access'    => __( 'Access', 'lighthouse-connector' ),
			'security'  => __( 'Security', 'lighthouse-connector' ),
			'features'  => __( 'Functions', 'lighthouse-connector' ),
			'display'   => __( 'Display', 'lighthouse-connector' ),
			'retention' => __( 'Retention', 'lighthouse-connector' ),
			'privacy'   => __( 'GDPR', 'lighthouse-connector' ),
		) as $key => $label ) {
			$tabs[ $key ] = array(
				'label' => $label,
				'badge' => '',
			);
		}
		return $tabs;
	}

	/**
	 * Renders the settings page. Every tab is part of the page; switching shows it at once.
	 */
	public static function render() {
		if ( ! current_user_can( 'manage_options' ) ) {
			return;
		}
		$can_edit = self::can_edit();
		$locked   = LHC_State::settings_locked();
		$notice   = get_transient( 'lhc_notice_' . get_current_user_id() );
		delete_transient( 'lhc_notice_' . get_current_user_id() );
		$mode = self::color_mode();

		echo '<div class="wrap lhc-app" data-lhc-mode="' . esc_attr( $mode ) . '">';
		// Head and tab bar stay in view while the page scrolls.
		echo '<div class="lhc-top">';
		self::render_header( $mode, $locked );
		if ( is_multisite() ) {
			echo '</div><div class="lhc-notice is-warn">' . esc_html__( 'Multisite installations are not supported.', 'lighthouse-connector' ) . '</div></div>';
			return;
		}
		$tabs = self::tabs();
		// phpcs:ignore WordPress.Security.NonceVerification.Recommended -- only selects the tab to show.
		$tab = isset( $_GET['tab'] ) ? sanitize_key( wp_unslash( $_GET['tab'] ) ) : '';
		if ( 'site' === $tab ) {
			$tab = 'access';
		}
		if ( ! isset( $tabs[ $tab ] ) ) {
			$tab = LHC_State::slots() ? 'c' . LHC_State::slot() : 'new';
		}
		echo '<nav class="lhc-tabs" role="tablist" aria-label="' . esc_attr__( 'Areas', 'lighthouse-connector' ) . '">';
		foreach ( $tabs as $key => $entry ) {
			printf(
				'<a class="lhc-tab%s" role="tab" aria-selected="%s" href="%s" data-lhc-tab="%s">%s%s</a>',
				$key === $tab ? ' is-active' : '',
				$key === $tab ? 'true' : 'false',
				esc_url( self::url( array( 'tab' => $key ) ) ),
				esc_attr( $key ),
				esc_html( $entry['label'] ),
				'' !== $entry['badge'] ? '<span class="lhc-badge' . ( ! empty( $entry['kind'] ) ? ' ' . esc_attr( $entry['kind'] ) : '' ) . '">' . esc_html( $entry['badge'] ) . '</span>' : ''
			);
		}
		echo '</nav></div>';
		// WordPress moves notices of other plugins below the first heading of the page.
		echo '<h2 class="screen-reader-text">' . esc_html__( 'Notices', 'lighthouse-connector' ) . '</h2><hr class="wp-header-end" style="display:none">';
		if ( is_array( $notice ) ) {
			printf( '<div class="lhc-notice %s" role="status">%s</div>', 'ok' === $notice[0] ? 'is-ok' : 'is-error', esc_html( $notice[1] ) );
		}
		if ( lhc_is_disabled() ) {
			echo wp_kses_post( __( '<div class="lhc-notice is-warn">The connector is switched off by <code>LIGHTHOUSE_CONNECTOR_DISABLED</code>. Commands from Lighthouse are not accepted.</div>', 'lighthouse-connector' ) );
		}
		if ( LHC_Provision::pending() ) {
			echo '<div class="lhc-notice is-warn">' . esc_html__( 'The pairing package that came with the connector could not be used yet: Lighthouse was not reachable. The connector tries again with the next view of the backend.', 'lighthouse-connector' ) . '</div>';
		}
		if ( ! $can_edit ) {
			echo '<div class="lhc-notice">' . esc_html__( 'The technical user can only view these settings.', 'lighthouse-connector' ) . '</div>';
		} elseif ( $locked ) {
			/* translators: %s: name of the primary instance */
			echo '<div class="lhc-notice">' . esc_html( sprintf( __( 'The settings are locked and are changed in the primary instance “%s”.', 'lighthouse-connector' ), (string) LHC_State::state_of( LHC_State::primary(), 'instance_name' ) ) );
			if ( LHC_Recovery::is_set() ) {
				echo ' <a href="' . esc_url( admin_url( 'options-general.php?page=lighthouse-connector&tab=access#lhc-recovery' ) ) . '" data-lhc-goto="access">' . esc_html__( 'Unlock with the recovery key', 'lighthouse-connector' ) . '</a>';
			}
			echo '</div>';
		}
		if ( LHC_State::paired_slots() && ! LHC_State::primary() ) {
			echo '<div class="lhc-notice is-warn">' . esc_html__( 'None of the connected instances is the primary instance. Only the primary instance can update and protect the connector.', 'lighthouse-connector' ) . '</div>';
		}

		$editable = $can_edit && ! $locked;
		foreach ( array_keys( $tabs ) as $key ) {
			printf( '<section class="lhc-panel" role="tabpanel" data-lhc-panel="%s"%s>', esc_attr( $key ), $key === $tab ? '' : ' hidden' );
			if ( 'new' === $key ) {
				self::render_pairing_form( $editable );
			} elseif ( 'access' === $key ) {
				self::render_access( $editable );
			} elseif ( 'security' === $key ) {
				self::render_security( $editable, $can_edit );
			} elseif ( 'features' === $key ) {
				self::render_features( $editable );
			} elseif ( 'display' === $key ) {
				self::render_display( $editable );
			} elseif ( 'retention' === $key ) {
				self::render_retention( $editable );
			} elseif ( 'privacy' === $key ) {
				echo '<div class="lhc-bar"><h2>' . esc_html__( 'Privacy report', 'lighthouse-connector' ) . '</h2></div>';
				LHC_Privacy::render();
			} else {
				$slot = (int) substr( $key, 1 );
				LHC_State::in_slot(
					$slot,
					function () use ( $slot, $key, $editable, $can_edit ) {
						self::render_connection( $slot, $key, $editable, $can_edit );
					}
				);
			}
			echo '</section>';
		}
		// Confirmation and feedback of the page.
		echo '<dialog class="lhc-dialog" aria-labelledby="lhc-dialog-title"><div class="lhc-dialog-body"><h2 id="lhc-dialog-title">' . esc_html__( 'Please confirm', 'lighthouse-connector' ) . '</h2><p data-lhc-question></p></div>';
		echo '<div class="lhc-actions"><button type="button" class="lhc-btn" data-lhc-no>' . esc_html__( 'Cancel', 'lighthouse-connector' ) . '</button><button type="button" class="lhc-btn primary" data-lhc-yes></button></div></dialog>';
		echo '<div class="lhc-toast" role="status" aria-live="polite" hidden></div>';
		echo '</div>';
	}

	/**
	 * Head of the page: name, version, state and the display mode.
	 *
	 * @param string $mode   Display mode of the user.
	 * @param bool   $locked Whether the settings are locked.
	 */
	private static function render_header( $mode, $locked ) {
		$paired = count( LHC_State::paired_slots() );
		echo '<header class="lhc-page-header"><div class="lhc-page-header__icon" aria-hidden="true">' . self::icon() . '</div>'; // phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- fixed inline SVG.
		echo '<div class="lhc-page-header__title"><h1>WP Lighthouse Connector</h1><div class="lhc-page-header__meta"><span class="lhc-status" id="lhc-status">';
		if ( lhc_is_disabled() ) {
			echo '<span class="lhc-badge off">' . esc_html__( 'Switched off', 'lighthouse-connector' ) . '</span>';
		}
		if ( $paired ) {
			/* translators: %d: number of connected instances */
			echo '<span class="lhc-badge ok">' . esc_html( sprintf( _n( '%d instance connected', '%d instances connected', $paired, 'lighthouse-connector' ), $paired ) ) . '</span>';
		} else {
			echo '<span class="lhc-badge off">' . esc_html__( 'Not connected', 'lighthouse-connector' ) . '</span>';
		}
		if ( LHC_Guard::is_protected() ) {
			echo '<span class="lhc-badge ok">' . esc_html__( 'Protected against deactivation', 'lighthouse-connector' ) . '</span>';
		}
		if ( $locked ) {
			echo '<span class="lhc-badge">' . esc_html__( 'Settings locked', 'lighthouse-connector' ) . '</span>';
		}
		/* translators: %s: version number */
		echo '</span><span class="lhc-version">' . esc_html( sprintf( __( 'Version %s', 'lighthouse-connector' ), LHC_VERSION ) ) . '</span></div></div>';
		// The save actions of the tab in view are shown here; the display mode stays the last element.
		echo '<div class="lhc-page-header__actions"><span class="lhc-page-header__save" data-lhc-head-actions></span>';
		echo '<div class="lhc-mode" role="group" aria-label="' . esc_attr__( 'Display', 'lighthouse-connector' ) . '">';
		foreach ( array(
			'auto'  => __( 'Automatic', 'lighthouse-connector' ),
			'light' => __( 'Light', 'lighthouse-connector' ),
			'dark'  => __( 'Dark', 'lighthouse-connector' ),
		) as $key => $label ) {
			printf( '<button type="button" data-lhc-mode-choice="%s" aria-pressed="%s">%s</button>', esc_attr( $key ), $key === $mode ? 'true' : 'false', esc_html( $label ) );
		}
		echo '</div></div></header>';
	}

	/**
	 * The symbol of the page head.
	 *
	 * Icon "lighthouse" from Lucide (https://lucide.dev), ISC License,
	 * Copyright (c) Lucide Icons and Contributors.
	 *
	 * @return string Inline SVG.
	 */
	private static function icon() {
		return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3V2"/><path d="M16.066 16.865 7 22l2-11V6a3 3 0 016 0v5l2 11"/><path d="m19.792 4.5.866-.5"/><path d="m19.797 13.5.866.5"/><path d="M21 9h1"/><path d="M3 9H2"/><path d="m4.203 13.5-.866.5"/><path d="M4.208 4.5 3.342 4"/><path d="M5.5 22h13"/><path d="m7.932 16.875 7.377-4.178"/><path d="M8 11h8"/><path d="M8 7h8"/></svg>';
	}

	/**
	 * Form for the pairing package.
	 *
	 * @param bool $editable Whether the form is active.
	 */
	private static function render_pairing_form( $editable ) {
		echo '<div class="lhc-bar"><h2>' . esc_html__( 'Pairing package', 'lighthouse-connector' ) . '</h2></div><div class="lhc-card">';
		if ( ! LHC_State::paired_slots() ) {
			echo '<p>' . esc_html__( 'This site is not connected to any Lighthouse instance.', 'lighthouse-connector' ) . '</p>';
		} elseif ( LHC_State::g( 'approval_required' ) && LHC_State::primary() ) {
			echo '<p>' . esc_html__( 'A further instance can serve the site only once the primary instance has approved it. The primary instance sets what it may do.', 'lighthouse-connector' ) . '</p>';
		}
		if ( ! $editable ) {
			echo '</div>';
			return;
		}
		self::form_open( 'lhc_pair', 'new' );
		echo '<div class="lhc-row"><label for="lhc_package">' . esc_html__( 'Pairing package', 'lighthouse-connector' ) . '</label>';
		echo '<textarea id="lhc_package" name="lhc_package" rows="6" class="lhc-field" required spellcheck="false" placeholder="LHPAIR1.…"></textarea></div>';
		echo '<div class="lhc-row"><label for="lhc_package_file">' . esc_html__( 'Or from a file', 'lighthouse-connector' ) . '</label><input type="file" id="lhc_package_file" accept=".txt,text/plain"></div>';
		echo '<div class="lhc-actions">';
		self::button( __( 'Pair', 'lighthouse-connector' ), 'primary', 'lhc_pair_submit' );
		echo '</div></form></div>';
	}

	/**
	 * One connection: status, what the instance may do, its technical user, its log.
	 * Runs with the slot of the connection in use.
	 *
	 * @param int    $slot     Slot.
	 * @param string $tab      Tab of the connection.
	 * @param bool   $editable Whether settings can be changed.
	 * @param bool   $can_edit Whether the user may trigger actions at all.
	 */
	private static function render_connection( $slot, $tab, $editable, $can_edit ) {
		$state   = LHC_State::get();
		$paired  = LHC_State::is_paired();
		$primary = LHC_State::is_primary();
		$tech_id = LHC_Tech_User::id();
		$tech    = $tech_id ? get_userdata( $tech_id ) : null;
		$name    = ! empty( $state['instance_name'] ) ? (string) $state['instance_name'] : 'Lighthouse';
		$form    = 'lhc-caps-' . $slot;

		if ( ! $paired ) {
			echo '<div class="lhc-bar"><h2>' . esc_html( $name ) . '</h2></div>';
			echo '<div class="lhc-card"><h2>' . esc_html__( 'Connection', 'lighthouse-connector' ) . '</h2><dl class="lhc-facts">';
			printf( '<dt>%s</dt><dd>%s</dd>', esc_html__( 'Instance', 'lighthouse-connector' ), esc_html( $name ) );
			printf(
				'<dt>%s</dt><dd><span class="lhc-badge off">%s</span>%s</dd>',
				esc_html__( 'State', 'lighthouse-connector' ),
				esc_html__( 'disconnected', 'lighthouse-connector' ),
				! empty( $state['unpaired_at'] ) ? ' ' . esc_html( sprintf( __( 'since %s', 'lighthouse-connector' ), wp_date( 'd.m.Y H:i', (int) $state['unpaired_at'] ) ) ) : ''
			);
			if ( $tech ) {
				printf( '<dt>%s</dt><dd><code>%s</code></dd>', esc_html__( 'Technical user', 'lighthouse-connector' ), esc_html( $tech->user_login ) );
			}
			echo '</dl>';
			if ( $editable ) {
				echo '<div class="lhc-actions">';
				printf( '<a class="lhc-btn" href="%s">%s</a>', esc_url( self::url( array( 'tab' => 'new' ) ) ), esc_html__( 'Pair again', 'lighthouse-connector' ) );
				self::form_open(
					'lhc_remove',
					$tab,
					$slot,
					array(
						'confirm' => __( 'Remove the entry with its technical user and log?', 'lighthouse-connector' ),
						'danger'  => true,
					)
				);
				self::button( __( 'Remove entry', 'lighthouse-connector' ), 'danger' );
				echo '</form></div>';
			}
			echo '</div>';
			self::render_log( $slot );
			return;
		}

		$approved = LHC_State::is_approved();
		$mode     = LHC_Pull::mode();
		self::bar( $name, $form, $editable, 'lhc_caps_save_' . $slot );
		echo '<div class="lhc-grid"><div class="lhc-card"><h2>' . esc_html__( 'Connection', 'lighthouse-connector' ) . '</h2><dl class="lhc-facts">';
		$status = $approved ? '<span class="lhc-badge ok">' . esc_html__( 'connected', 'lighthouse-connector' ) . '</span>' : '<span class="lhc-badge warn">' . esc_html__( 'waiting for approval by the primary instance', 'lighthouse-connector' ) . '</span>';
		if ( $primary ) {
			$status .= ' <span class="lhc-badge">' . esc_html__( 'Primary instance', 'lighthouse-connector' ) . '</span>';
		}
		$rows = array(
			__( 'Instance', 'lighthouse-connector' )       => esc_html( $name ),
			__( 'State', 'lighthouse-connector' )          => $status,
			__( 'Address', 'lighthouse-connector' )        => '<code>' . esc_html( isset( $state['url'] ) ? (string) $state['url'] : '' ) . '</code>',
			__( 'Fingerprint', 'lighthouse-connector' )    => '<code>' . esc_html( LHC_Crypto::fingerprint( (string) $state['instance_key'], (string) $state['site_public'] ) ) . '</code>',
			__( 'Connected since', 'lighthouse-connector' ) => esc_html( ! empty( $state['paired_at'] ) ? wp_date( 'd.m.Y H:i', (int) $state['paired_at'] ) : '' ),
			__( 'Last contact', 'lighthouse-connector' )   => esc_html( ! empty( $state['last_contact'] ) ? wp_date( 'd.m.Y H:i', (int) $state['last_contact'] ) : __( 'none yet', 'lighthouse-connector' ) ),
			__( 'Operating mode', 'lighthouse-connector' ) => esc_html( 'pull' === $mode ? __( 'The site polls for commands itself', 'lighthouse-connector' ) : __( 'Lighthouse calls the site directly', 'lighthouse-connector' ) ),
		);
		if ( 'pull' === $mode ) {
			$rows[ __( 'Last poll', 'lighthouse-connector' ) ] = esc_html( ! empty( $state['last_poll'] ) ? wp_date( 'd.m.Y H:i:s', (int) $state['last_poll'] ) : __( 'none yet', 'lighthouse-connector' ) );
			if ( ! empty( $state['last_poll_error'] ) ) {
				$rows[ __( 'Last error', 'lighthouse-connector' ) ] = esc_html( (string) $state['last_poll_error'] );
			}
			// Without visitors the cron of WordPress does not run; a cron job of the hosting provider fills in.
			$rows[ __( 'Cron job (every minute)', 'lighthouse-connector' ) ] = '<code class="lhc-copy" data-lhc-cron>' . esc_html( LHC_Pull::cron_url() ) . '</code>';
		}
		foreach ( $rows as $label => $value ) {
			// phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- every value is escaped above.
			printf( '<dt>%s</dt><dd>%s</dd>', esc_html( $label ), $value );
		}
		echo '</dl>';
		if ( $can_edit ) {
			echo '<div class="lhc-actions">';
			if ( $approved ) {
				self::form_open( 'lhc_report', $tab, $slot );
				self::button( __( 'Send report now', 'lighthouse-connector' ) );
				echo '</form>';
				if ( 'pull' === $mode ) {
					self::form_open( 'lhc_poll', $tab, $slot );
					self::button( __( 'Poll now', 'lighthouse-connector' ) );
					echo '</form>';
				}
			} elseif ( $editable ) {
				self::form_open( 'lhc_approve', $tab, $slot );
				self::button( __( 'Approve here', 'lighthouse-connector' ) );
				echo '</form>';
			}
			if ( $editable && ! $primary ) {
				self::form_open( 'lhc_primary', $tab, $slot, array( 'confirm' => __( 'Make this instance the primary instance? It may then update and protect the connector and change the settings of the site.', 'lighthouse-connector' ) ) );
				self::button( __( 'Make primary instance', 'lighthouse-connector' ) );
				echo '</form>';
			}
			echo '</div>';
		}
		if ( 'pull' === $mode && ! ( defined( 'DISABLE_WP_CRON' ) && DISABLE_WP_CRON ) ) {
			echo wp_kses_post( __( '<p class="lhc-hint">Polling runs through WP-Cron and therefore only when the site is visited. For regular polling on sites with few visitors, set up a system cron that calls <code>wp-cron.php</code> every minute.</p>', 'lighthouse-connector' ) );
		}
		echo '</div>';

		$granted = LHC_State::caps();
		$labels  = LHC_State::known_caps();
		$helps   = array(
			'login'      => __( 'Opens the backend with your own account of the site.', 'lighthouse-connector' ),
			'login_tech' => __( 'Opens the backend as the technical user, without an account of your own. Only through Lighthouse; a session lasts at most 8 hours.', 'lighthouse-connector' ),
		);
		echo '<div class="lhc-card"><h2>' . esc_html__( 'What this instance may do on the site', 'lighthouse-connector' ) . '</h2>';
		self::form_open( 'lhc_save', $tab, $slot, array( 'id' => $form ) );
		echo '<fieldset' . ( $editable ? '' : ' disabled' ) . '>';
		foreach ( $labels as $cap => $label ) {
			self::switch_row(
				'lhc_caps[]',
				in_array( $cap, $granted, true ),
				$label,
				isset( $helps[ $cap ] ) ? $helps[ $cap ] : '',
				array(
					'value'    => $cap,
					'disabled' => 'inventory' === $cap,
				)
			);
		}
		echo '<h3>' . esc_html__( 'Changes to the permissions', 'lighthouse-connector' ) . '</h3>';
		self::switch_row( 'lhc_caps_locked', LHC_State::caps_locked(), __( 'Changeable only here', 'lighthouse-connector' ), __( 'Without the tick, the instance itself sets what it may do on this site.', 'lighthouse-connector' ) );
		echo '<h3>' . esc_html__( 'Technical user', 'lighthouse-connector' ) . '</h3>';
		printf( '<p>%s</p>', $tech ? '<code>' . esc_html( $tech->user_login ) . '</code> – ' . esc_html__( 'Sign-in only through this instance', 'lighthouse-connector' ) : esc_html__( 'Not created yet.', 'lighthouse-connector' ) );
		self::switch_row( 'lhc_hide_user', ! empty( $state['hide_tech_user'] ), __( 'Hide in the user list', 'lighthouse-connector' ) );
		echo '</fieldset></form></div></div>';

		if ( $editable ) {
			echo '<div class="lhc-card"><h2>' . esc_html__( 'Disconnect', 'lighthouse-connector' ) . '</h2>';
			self::form_open(
				'lhc_unpair',
				$tab,
				$slot,
				array(
					'confirm' => __( 'Really disconnect from this Lighthouse instance?', 'lighthouse-connector' ),
					'danger'  => true,
				)
			);
			self::switch_row( 'lhc_delete_user', false, __( 'Delete the technical user and log of this connection', 'lighthouse-connector' ) );
			echo '<div class="lhc-actions">';
			self::button( __( 'Disconnect', 'lighthouse-connector' ), 'danger' );
			echo '</div></form></div>';
		}
		self::render_log( $slot );
	}

	/**
	 * Access to the site: who changes the settings, further instances and the content of
	 * removed technical users.
	 *
	 * @param bool $editable Whether settings can be changed.
	 */
	private static function render_access( $editable ) {
		$primary = LHC_State::primary();
		self::bar( __( 'Access', 'lighthouse-connector' ), 'lhc-access', $editable, 'lhc_access_save' );
		self::form_open( 'lhc_site', 'access', 0, array( 'id' => 'lhc-access' ) );
		echo '<input type="hidden" name="lhc_part" value="access">';
		echo '<fieldset' . ( $editable ? '' : ' disabled' ) . '><div class="lhc-grid">';
		echo '<div class="lhc-card"><h2>' . esc_html__( 'Site management', 'lighthouse-connector' ) . '</h2>';
		self::switch_row( 'lhc_lock', (bool) LHC_State::g( 'settings_locked' ), __( 'Change settings only from the primary instance', 'lighthouse-connector' ), __( 'This page is then read-only. The primary instance can lift this.', 'lighthouse-connector' ), array( 'disabled' => ! $primary ) );
		self::switch_row( 'lhc_approval', (bool) LHC_State::g( 'approval_required' ), __( 'Manage further Lighthouse instances of this site through the primary instance', 'lighthouse-connector' ), __( 'New connections wait for approval; the primary instance sets what they may do.', 'lighthouse-connector' ) );
		echo '</div>';
		echo '<div class="lhc-card"><h2>' . esc_html__( 'Technical users', 'lighthouse-connector' ) . '</h2><div class="lhc-row"><label for="lhc_reassign">' . esc_html__( 'On removal, hand content over to', 'lighthouse-connector' ) . '</label><select class="lhc-field" id="lhc_reassign" name="lhc_reassign">';
		$current = (string) (int) LHC_State::g( 'reassign_to' );
		foreach ( self::reassign_options() as $value => $label ) {
			printf( '<option value="%s"%s>%s</option>', esc_attr( $value ), selected( (string) $value, $current, false ), esc_html( $label ) );
		}
		echo '</select></div></div>';
		echo '</div></fieldset></form>';
		self::render_recovery();
	}

	/**
	 * Recovery key: its state and, while something is locked, the entry that lifts the lock.
	 */
	private static function render_recovery() {
		if ( ! LHC_Recovery::is_set() || ! self::can_edit() ) {
			return;
		}
		$state = LHC_Recovery::state();
		echo '<div class="lhc-card" id="lhc-recovery"><h2>' . esc_html__( 'Recovery', 'lighthouse-connector' ) . '</h2><dl class="lhc-facts">';
		echo '<dt>' . esc_html__( 'Key stored', 'lighthouse-connector' ) . '</dt><dd>';
		/* translators: 1: date, 2: fingerprint */
		echo esc_html( sprintf( __( '%1$s · ID %2$s', 'lighthouse-connector' ), wp_date( 'd.m.Y H:i', (int) $state['set_at'] ), strtoupper( implode( '-', str_split( $state['fp'], 4 ) ) ) ) );
		echo '</dd>';
		if ( $state['used_at'] ) {
			echo '<dt>' . esc_html__( 'Last used', 'lighthouse-connector' ) . '</dt><dd>';
			/* translators: 1: date, 2: login */
			echo esc_html( sprintf( __( '%1$s by %2$s', 'lighthouse-connector' ), wp_date( 'd.m.Y H:i', (int) $state['used_at'] ), $state['used_by'] ) );
			echo '</dd>';
		}
		echo '</dl>';
		if ( LHC_Recovery::needed() ) {
			self::form_open( 'lhc_recover', 'access', 0, array( 'confirm' => __( 'Lift the settings lock and the protection against deactivation? The primary instance learns this with the next report.', 'lighthouse-connector' ) ) );
			echo '<div class="lhc-row lhc-row-apart"><label for="lhc_recovery_key">' . esc_html__( 'Recovery key', 'lighthouse-connector' ) . '</label><input type="password" id="lhc_recovery_key" name="lhc_recovery_key" class="lhc-field" autocomplete="off" spellcheck="false" required></div>';
			echo '<div class="lhc-actions">';
			self::button( __( 'Lift the lock', 'lighthouse-connector' ), 'primary' );
			echo '</div></form>';
		} else {
			echo '<p><span class="lhc-badge">' . esc_html__( 'Nothing locked', 'lighthouse-connector' ) . '</span></p>';
		}
		echo '</div>';
	}

	/**
	 * Display: the menu entry, updates in the plugin list and the user overview of Lighthouse.
	 *
	 * @param bool $editable Whether settings can be changed.
	 */
	private static function render_display( $editable ) {
		self::bar( __( 'Display', 'lighthouse-connector' ), 'lhc-display', $editable, 'lhc_display_save' );
		self::form_open( 'lhc_site', 'display', 0, array( 'id' => 'lhc-display' ) );
		echo '<input type="hidden" name="lhc_part" value="display">';
		echo '<fieldset' . ( $editable ? '' : ' disabled' ) . '><div class="lhc-grid">';
		echo '<div class="lhc-card"><h2>' . esc_html__( 'WordPress backend', 'lighthouse-connector' ) . '</h2>';
		self::switch_row( 'lhc_show_menu', self::menu_visible(), __( 'Show in the menu under “Settings”', 'lighthouse-connector' ), __( 'When hidden, this page stays reachable from the plugin list.', 'lighthouse-connector' ) );
		self::switch_row( 'lhc_show_updates', (bool) LHC_State::g( 'show_updates' ), __( 'Show updates from Lighthouse in the plugin list', 'lighthouse-connector' ), __( 'Plugins from a Lighthouse repository are then updated only from Lighthouse, not from WordPress.org.', 'lighthouse-connector' ) );
		echo '</div>';
		echo '<div class="lhc-card"><h2>' . esc_html__( 'User overview in Lighthouse', 'lighthouse-connector' ) . '</h2><div class="lhc-row"><label for="lhc_overview_search">' . esc_html__( 'Only accounts with these roles', 'lighthouse-connector' ) . '</label>';
		$options = array();
		foreach ( self::role_options() as $key => $label ) {
			$options[] = array(
				'value' => (string) $key,
				'label' => (string) $label,
			);
		}
		$chosen = self::overview_roles();
		printf( '<div class="lhc-multi" data-lhc-multi="lhc_overview_roles[]" data-lhc-options="%s">', esc_attr( wp_json_encode( $options ) ) );
		$names = self::role_options();
		foreach ( $chosen as $role ) {
			printf( '<span class="lhc-chip" data-value="%1$s"><span>%2$s</span><button type="button" aria-label="%3$s">×</button><input type="hidden" name="lhc_overview_roles[]" value="%1$s"></span>', esc_attr( $role ), esc_html( isset( $names[ $role ] ) ? $names[ $role ] : $role ), esc_attr( __( 'Remove', 'lighthouse-connector' ) . ': ' . ( isset( $names[ $role ] ) ? $names[ $role ] : $role ) ) );
		}
		printf( '<input type="text" class="lhc-multi-search" id="lhc_overview_search" autocomplete="off" placeholder="%s" role="combobox" aria-expanded="false"><ul class="lhc-multi-list" role="listbox" hidden></ul></div>', esc_attr__( 'Add role …', 'lighthouse-connector' ) );
		echo '<p class="lhc-hint">' . esc_html__( 'Without a selection all accounts appear; the user list of the site always shows all.', 'lighthouse-connector' ) . '</p></div></div>';
		echo '</div></fieldset></form>';
	}

	/**
	 * Turns an entered period of the activity log into one that may be stored: 0 for good,
	 * otherwise a number of days within the range.
	 *
	 * @param mixed $days    Entered days.
	 * @param bool  $forever Whether the entries are to be kept for good.
	 * @return int
	 */
	public static function clean_activity_days( $days, $forever ) {
		if ( $forever ) {
			return 0;
		}
		$days = absint( $days );
		return 0 === $days ? (int) LHC_State::GLOBAL_DEFAULTS['activity_days'] : max( LHC_State::LOG_DAYS_MIN, min( LHC_State::LOG_DAYS_MAX, $days ) );
	}

	/**
	 * Retention of what the connector keeps.
	 *
	 * @param bool $editable Whether settings can be changed.
	 */
	private static function render_retention( $editable ) {
		self::bar( __( 'Retention', 'lighthouse-connector' ), 'lhc-retention', $editable, 'lhc_retention_save' );
		self::form_open( 'lhc_site', 'retention', 0, array( 'id' => 'lhc-retention' ) );
		echo '<input type="hidden" name="lhc_part" value="retention">';
		echo '<fieldset' . ( $editable ? '' : ' disabled' ) . '><div class="lhc-grid"><div class="lhc-card"><h2>' . esc_html__( 'Log', 'lighthouse-connector' ) . '</h2>';
		printf(
			'<div class="lhc-row"><label for="lhc_log_days">%s</label><div class="lhc-inline"><input type="number" class="lhc-field small" id="lhc_log_days" name="lhc_log_days" min="%d" max="%d" value="%d"></div></div>',
			esc_html__( 'Retention of the log (days)', 'lighthouse-connector' ),
			(int) LHC_State::LOG_DAYS_MIN,
			(int) LHC_State::LOG_DAYS_MAX,
			0 === LHC_State::log_days() ? (int) LHC_State::GLOBAL_DEFAULTS['log_days'] : (int) LHC_State::log_days()
		);
		printf(
			'<label class="lhc-switch"><input type="checkbox" role="switch" id="lhc_log_forever" name="lhc_log_forever" value="1" data-lhc-forever="lhc_log_days"%s><span class="lhc-label">%s</span></label>',
			checked( 0 === LHC_State::log_days(), true, false ),
			esc_html__( 'Keep the log for good', 'lighthouse-connector' )
		);
		echo '<p class="lhc-hint">' . esc_html__( 'Applies to the log of every connection and to the notes about backend sessions.', 'lighthouse-connector' ) . '</p>';
		echo '</div><div class="lhc-card"><h2>' . esc_html__( 'Activity', 'lighthouse-connector' ) . '</h2>';
		printf(
			'<div class="lhc-row"><label for="lhc_activity_days">%s</label><div class="lhc-inline"><input type="number" class="lhc-field small" id="lhc_activity_days" name="lhc_activity_days" min="%d" max="%d" value="%d"></div></div>',
			esc_html__( 'Retention of the activity on the site (days)', 'lighthouse-connector' ),
			(int) LHC_State::LOG_DAYS_MIN,
			(int) LHC_State::LOG_DAYS_MAX,
			0 === LHC_Activity::days() ? (int) LHC_State::GLOBAL_DEFAULTS['activity_days'] : (int) LHC_Activity::days()
		);
		printf(
			'<label class="lhc-switch"><input type="checkbox" role="switch" id="lhc_activity_forever" name="lhc_activity_forever" value="1" data-lhc-forever="lhc_activity_days"%s><span class="lhc-label">%s</span></label>',
			checked( 0 === LHC_Activity::days(), true, false ),
			esc_html__( 'Keep the activity on the site for good', 'lighthouse-connector' )
		);
		echo '<p class="lhc-hint">' . esc_html__( 'Lighthouse fetches the entries soon after they were noted and keeps them for the period set there.', 'lighthouse-connector' ) . '</p>';
		echo '</div><div class="lhc-card"><h2>' . esc_html__( 'Fixed periods', 'lighthouse-connector' ) . '</h2><dl class="lhc-facts">';
		foreach ( array(
			__( 'Sign-in links', 'lighthouse-connector' ) => __( '60 seconds, once', 'lighthouse-connector' ),
			__( 'Session as the Lighthouse user', 'lighthouse-connector' ) => __( 'at most 8 hours', 'lighthouse-connector' ),
			__( 'Queue', 'lighthouse-connector' )         => __( 'until the result was fetched', 'lighthouse-connector' ),
		) as $label => $value ) {
			printf( '<dt>%s</dt><dd>%s</dd>', esc_html( $label ), esc_html( $value ) );
		}
		echo '</dl></div></div></fieldset></form>';
	}

	/**
	 * Saves the switches for functions and e-mails of WordPress.
	 */
	public static function action_features() {
		self::guard( 'lhc_features' );
		$checked = isset( $_POST['lhc_features'] ) && is_array( $_POST['lhc_features'] ) ? array_map( 'sanitize_key', wp_unslash( $_POST['lhc_features'] ) ) : array();
		$changes = array();
		foreach ( array_diff( LHC_Features::keys(), LHC_Features::EXPOSED ) as $key ) {
			$changes[ $key ] = in_array( $key, $checked, true );
		}
		LHC_Features::set( $changes );
		LHC_State::log( 'settings', wp_get_current_user()->user_login, true, __( 'Functions of the site changed locally', 'lighthouse-connector' ) );
		LHC_Heartbeat::soon();
		self::back( 'ok', __( 'Saved.', 'lighthouse-connector' ) );
	}

	/**
	 * Functions of WordPress the site does without, and the e-mails WordPress sends on its own.
	 *
	 * @param bool $editable Whether the settings can be changed here.
	 */
	private static function render_features( $editable ) {
		self::bar( __( 'Functions', 'lighthouse-connector' ), 'lhc-features', $editable, 'lhc_features_save' );
		self::form_open( 'lhc_features', 'features', 0, array( 'id' => 'lhc-features' ) );
		echo '<fieldset' . ( $editable ? '' : ' disabled' ) . '><div class="lhc-grid">';
		$switches = LHC_Features::switches();
		foreach ( array(
			__( 'Functions of the backend', 'lighthouse-connector' ) => LHC_Features::FUNCTIONS,
			__( 'E-mails of WordPress', 'lighthouse-connector' )   => array_merge( LHC_Features::MAILS, LHC_Features::REPORT ),
		) as $title => $keys ) {
			echo '<div class="lhc-card"><h2>' . esc_html( $title ) . '</h2>';
			foreach ( $keys as $key ) {
				self::switch_row( 'lhc_features[]', LHC_Features::is_on( $key ), $switches[ $key ]['label'], (string) $switches[ $key ]['help'], array( 'value' => $key ) );
			}
			echo '</div>';
		}
		echo '</div></fieldset></form>';
	}

	/**
	 * Security of the site: protective switches, trusted proxies and the protection against
	 * deactivation.
	 *
	 * @param bool $editable Whether the settings can be changed here.
	 * @param bool $can_edit Whether the current user may change settings at all.
	 */
	private static function render_security( $editable, $can_edit ) {
		self::bar( __( 'Security', 'lighthouse-connector' ), 'lhc-security', $editable, 'lhc_security_save' );
		self::form_open( 'lhc_security', 'security', 0, array( 'id' => 'lhc-security' ) );
		echo '<fieldset' . ( $editable ? '' : ' disabled' ) . '><div class="lhc-grid">';
		echo '<div class="lhc-card"><h2>' . esc_html__( 'Protective switches', 'lighthouse-connector' ) . '</h2>';
		foreach ( LHC_Harden::switches() as $key => $switch ) {
			self::switch_row( 'lhc_harden[]', LHC_Harden::is_on( $key ), $switch['label'], (string) $switch['help'], array( 'value' => $key ) );
		}
		echo '</div>';
		echo '<div class="lhc-card"><h2>' . esc_html__( 'Functions for visitors', 'lighthouse-connector' ) . '</h2>';
		$switches = LHC_Features::switches();
		foreach ( LHC_Features::EXPOSED as $key ) {
			self::switch_row( 'lhc_exposed[]', LHC_Features::is_on( $key ), $switches[ $key ]['label'], (string) $switches[ $key ]['help'], array( 'value' => $key ) );
		}
		self::render_rest_open();
		echo '</div>';
		self::render_headers_card();
		echo '<div class="lhc-card"><h2>' . esc_html__( 'Visitor address', 'lighthouse-connector' ) . '</h2><div class="lhc-row"><label for="lhc_proxies">' . esc_html__( 'Trusted proxies', 'lighthouse-connector' ) . '</label>';
		printf( '<textarea id="lhc_proxies" name="lhc_proxies" rows="4" class="lhc-field" spellcheck="false" placeholder="%s">%s</textarea></div>', esc_attr__( 'One entry per line', 'lighthouse-connector' ), esc_textarea( implode( "\n", LHC_Proxy::entries() ) ) );
		echo '<p class="lhc-hint">' . esc_html__( 'IP addresses or networks (CIDR) of the reverse proxies in front of the site. Only for requests from there does the address in X-Forwarded-For count as the visitor address, for all plugins. Empty: off.', 'lighthouse-connector' ) . '</p></div>';
		echo '</div></fieldset></form>';
		self::render_headers_state( $editable );

		$until = LHC_Guard::unlocked_until();
		echo '<div class="lhc-card"><h2>' . esc_html__( 'Protection against deactivation', 'lighthouse-connector' ) . '</h2>';
		if ( ! LHC_Guard::is_protected() ) {
			echo '<p><span class="lhc-badge">' . esc_html__( 'off', 'lighthouse-connector' ) . '</span> ' . esc_html__( 'The primary instance switches the protection on.', 'lighthouse-connector' ) . '</p>';
		} elseif ( $until ) {
			/* translators: %s: time */
			echo '<p><span class="lhc-badge warn">' . esc_html( sprintf( __( 'Deactivation allowed until %s', 'lighthouse-connector' ), wp_date( 'H:i', $until ) ) ) . '</span></p>';
		} else {
			echo '<p><span class="lhc-badge ok">' . esc_html__( 'Deactivating and deleting locked', 'lighthouse-connector' ) . '</span></p>';
			if ( $can_edit ) {
				echo '<p class="lhc-hint">' . esc_html__( 'The primary instance creates an unlock code in the view of this site; it allows deactivation for 15 minutes.', 'lighthouse-connector' ) . '</p>';
				self::form_open( 'lhc_unlock', 'security' );
				echo '<div class="lhc-row"><label for="lhc_code">' . esc_html__( 'Unlock code', 'lighthouse-connector' ) . '</label><input type="text" id="lhc_code" name="lhc_code" class="lhc-field" autocomplete="off" spellcheck="false" placeholder="LHUNLOCK1.…" required></div>';
				echo '<div class="lhc-actions">';
				self::button( __( 'Unlock', 'lighthouse-connector' ) );
				echo '</div></form>';
			}
		}
		echo '</div>';
	}

	/**
	 * The namespaces that stay open to visitors, and who uses the REST API at all.
	 */
	private static function render_rest_open() {
		$names   = LHC_Rest_Map::namespace_options();
		$options = array();
		foreach ( $names as $key => $label ) {
			$options[] = array(
				'value' => (string) $key,
				'label' => (string) $label,
			);
		}
		echo '<div class="lhc-row"><label for="lhc_rest_open_search">' . esc_html__( 'Open to visitors nevertheless', 'lighthouse-connector' ) . '</label>';
		printf( '<div class="lhc-multi" data-lhc-multi="lhc_rest_open[]" data-lhc-options="%s">', esc_attr( wp_json_encode( $options ) ) );
		foreach ( LHC_Features::rest_open() as $namespace ) {
			printf( '<span class="lhc-chip" data-value="%1$s"><span>%2$s</span><button type="button" aria-label="%3$s">×</button><input type="hidden" name="lhc_rest_open[]" value="%1$s"></span>', esc_attr( $namespace ), esc_html( isset( $names[ $namespace ] ) ? $names[ $namespace ] : $namespace ), esc_attr__( 'Remove', 'lighthouse-connector' ) );
		}
		printf( '<input type="text" class="lhc-multi-search" id="lhc_rest_open_search" autocomplete="off" placeholder="%s" role="combobox" aria-expanded="false"><ul class="lhc-multi-list" role="listbox" hidden></ul></div></div>', esc_attr__( 'Add namespace …', 'lighthouse-connector' ) );
		$owners = LHC_Rest_Map::owners();
		echo '<table class="lhc-table lhc-rest-map"><thead><tr><th>' . esc_html__( 'Uses the REST API', 'lighthouse-connector' ) . '</th><th>' . esc_html__( 'Namespaces', 'lighthouse-connector' ) . '</th><th>' . esc_html__( 'Routes', 'lighthouse-connector' ) . '</th><th>' . esc_html__( 'Open to visitors', 'lighthouse-connector' ) . '</th></tr></thead><tbody>';
		foreach ( $owners as $owner ) {
			printf( '<tr><td>%s</td><td>%s</td><td>%d</td><td>%d</td></tr>', esc_html( $owner['name'] ), esc_html( implode( ', ', $owner['namespaces'] ) ), (int) $owner['routes'], (int) $owner['public'] );
		}
		if ( ! $owners ) {
			echo '<tr><td colspan="4">' . esc_html__( 'No routes found.', 'lighthouse-connector' ) . '</td></tr>';
		}
		echo '</tbody></table>';
	}

	/**
	 * The switches and choices of the security headers, inside the security form.
	 */
	private static function render_headers_card() {
		$config = LHC_Headers::config();
		$select = function ( $key, $label, array $options, $current, $show = '' ) {
			printf( '<div class="lhc-row"%s><label for="lhc_headers_%s">%s</label><select class="lhc-field" id="lhc_headers_%s" name="lhc_headers_%s">', '' !== $show ? ' data-lhc-show="' . esc_attr( $show ) . '"' : '', esc_attr( $key ), esc_html( $label ), esc_attr( $key ), esc_attr( $key ) );
			foreach ( $options as $value => $text ) {
				printf( '<option value="%s"%s>%s</option>', esc_attr( $value ), selected( (string) $value, (string) $current, false ), esc_html( $text ) );
			}
			echo '</select></div>';
		};
		$fields = array();
		foreach ( LHC_Headers::fields( 'headers' ) as $field ) {
			$fields[ $field['key'] ] = $field;
		}
		echo '<div class="lhc-card" id="lhc-headers"><h2>' . esc_html__( 'Security headers', 'lighthouse-connector' ) . '</h2>';
		foreach ( array_keys( LHC_Headers::NAMES ) as $key ) {
			$field = $fields[ 'headers_' . $key ];
			self::switch_row(
				'lhc_headers[]',
				$config['on'][ $key ],
				$field['label'],
				isset( $field['help'] ) ? (string) $field['help'] : '',
				array(
					'value' => $key,
					'id'    => 'lhc_headers_on_' . $key,
				)
			);
			if ( 'hsts' === $key ) {
				$select( 'hsts_age', $fields['headers_hsts_age']['label'], LHC_Headers::age_options(), $config['hsts_age'], 'lhc_headers_on_hsts' );
				echo '<div data-lhc-show="lhc_headers_on_hsts">';
				self::switch_row( 'lhc_headers_hsts_subdomains', $config['hsts_subdomains'], $fields['headers_hsts_subdomains']['label'], (string) $fields['headers_hsts_subdomains']['help'] );
				echo '</div>';
			}
			if ( 'frame' === $key ) {
				$select( 'frame_value', $fields['headers_frame_value']['label'], $fields['headers_frame_value']['options'], $config['frame_value'], 'lhc_headers_on_frame' );
			}
		}
		$select( 'method', $fields['headers_method']['label'], LHC_Headers::method_options(), $config['method'] );
		echo '</div>';
	}

	/**
	 * Where every security header comes from, with the notes of the last check.
	 *
	 * @param bool $editable Whether the settings can be changed here.
	 */
	private static function render_headers_state( $editable ) {
		$state  = LHC_Headers::state();
		$labels = LHC_Headers::source_labels();
		echo '<div class="lhc-card" id="lhc-headers-state"><h2>' . esc_html__( 'Security headers: state', 'lighthouse-connector' ) . '</h2>';
		if ( ! $state['checked_at'] ) {
			echo '<p>' . esc_html__( 'Not set up yet.', 'lighthouse-connector' ) . '</p>';
		} else {
			echo '<dl class="lhc-facts">';
			foreach ( LHC_Headers::NAMES as $key => $name ) {
				$source = isset( $state['sources'][ $key ] ) ? $state['sources'][ $key ] : 'off';
				$kind   = in_array( $source, array( 'upstream', 'htaccess', 'php' ), true ) ? ' ok' : ( 'missing' === $source ? ' warn' : '' );
				printf( '<dt>%s</dt><dd><span class="lhc-badge%s" data-source="%s">%s</span></dd>', esc_html( $name ), esc_attr( $kind ), esc_attr( $source ), esc_html( isset( $labels[ $source ] ) ? $labels[ $source ] : $source ) );
			}
			echo '</dl>';
			foreach ( $state['notes'] as $note ) {
				echo '<p class="lhc-hint" data-note="' . esc_attr( $note ) . '">' . esc_html( LHC_Headers::note_text( $note ) ) . '</p>';
			}
			/* translators: %s: date and time */
			echo '<p class="lhc-hint">' . esc_html( sprintf( __( 'Checked %s', 'lighthouse-connector' ), wp_date( get_option( 'date_format' ) . ' H:i', $state['checked_at'] ) ) ) . '</p>';
		}
		if ( $editable ) {
			self::form_open( 'lhc_headers_check', 'security' );
			echo '<div class="lhc-actions">';
			self::button( __( 'Check again', 'lighthouse-connector' ) );
			echo '</div></form>';
		}
		echo '</div>';
	}

	/**
	 * Log of a connection; the entries are loaded when the tab opens, page by page.
	 *
	 * @param int $slot Slot.
	 */
	private static function render_log( $slot ) {
		echo '<div class="lhc-card" data-lhc-log="' . (int) $slot . '"><h2>' . esc_html__( 'Log', 'lighthouse-connector' ) . '</h2>';
		echo '<div class="lhc-table-tools"><input type="search" class="lhc-field lhc-log-search" placeholder="' . esc_attr__( 'Search log …', 'lighthouse-connector' ) . '" aria-label="' . esc_attr__( 'Search log', 'lighthouse-connector' ) . '"><span class="lhc-count"></span></div>';
		echo '<div class="lhc-table-wrap"><table class="lhc-table"><thead><tr>';
		foreach ( array(
			't'   => __( 'Time', 'lighthouse-connector' ),
			'cmd' => __( 'Action', 'lighthouse-connector' ),
			'by'  => __( 'Triggered by', 'lighthouse-connector' ),
			'ok'  => __( 'Result', 'lighthouse-connector' ),
			'msg' => __( 'Message', 'lighthouse-connector' ),
		) as $key => $label ) {
			printf( '<th data-sort="%s"><button type="button">%s</button></th>', esc_attr( $key ), esc_html( $label ) );
		}
		echo '</tr></thead><tbody></tbody></table></div>';
		echo '<div class="lhc-pager"><button type="button" class="lhc-btn" data-lhc-prev disabled>' . esc_html__( 'Back', 'lighthouse-connector' ) . '</button><span data-lhc-page></span><button type="button" class="lhc-btn" data-lhc-next disabled>' . esc_html__( 'Next', 'lighthouse-connector' ) . '</button></div>';
		echo '</div>';
	}
}
