<?php
/**
 * What happened on the site without Lighthouse: changes made in WordPress itself.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Notes changes to plugins, themes, the core and administrators that were not made by a command
 * of Lighthouse, and the e-mails of WordPress that are switched off and reported instead. The
 * notes go to Lighthouse with the report of the site.
 */
class LHC_Events {

	const OPTION = 'lhc_events';
	const KEEP   = 300; // entries at most
	const REPORT = 100; // entries per report at most
	const TEXT   = 3000; // characters of the text of an e-mail at most

	/**
	 * How many commands of Lighthouse are running; while one runs, nothing is noted.
	 *
	 * @var int
	 */
	private static $commands = 0;

	/**
	 * Names of plugins about to be deleted, by file.
	 *
	 * @var array
	 */
	private static $leaving = array();

	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_action( 'activated_plugin', array( __CLASS__, 'plugin_activated' ) );
		add_action( 'deactivated_plugin', array( __CLASS__, 'plugin_deactivated' ) );
		add_action( 'delete_plugin', array( __CLASS__, 'plugin_leaving' ) );
		add_action( 'deleted_plugin', array( __CLASS__, 'plugin_deleted' ), 10, 2 );
		add_action( 'upgrader_process_complete', array( __CLASS__, 'upgraded' ), 20, 2 );
		// Routes change with the plugins and the theme; the map of the REST API is read anew then.
		foreach ( array( 'activated_plugin', 'deactivated_plugin', 'upgrader_process_complete', 'switch_theme', 'deleted_plugin' ) as $hook ) {
			add_action( $hook, array( 'LHC_Rest_Map', 'forget' ) );
		}
		add_action( 'switch_theme', array( __CLASS__, 'theme_switched' ) );
		add_action( 'deleted_theme', array( __CLASS__, 'theme_deleted' ), 10, 2 );
		add_action( 'set_user_role', array( __CLASS__, 'role_set' ), 10, 3 );
		add_action( 'add_user_role', array( __CLASS__, 'role_added' ), 10, 2 );
		add_action( 'remove_user_role', array( __CLASS__, 'role_removed' ), 10, 2 );
		add_action( 'delete_user', array( __CLASS__, 'user_leaving' ), 10, 3 );
	}

	/**
	 * Runs a command of Lighthouse; what it changes is not a change made on the site itself.
	 *
	 * @param callable $callback The command.
	 * @return mixed Its result.
	 */
	public static function during_command( $callback ) {
		++self::$commands;
		try {
			return call_user_func( $callback );
		} finally {
			--self::$commands;
		}
	}

	/**
	 * Whether a command of Lighthouse runs right now.
	 *
	 * @return bool
	 */
	public static function in_command() {
		return self::$commands > 0;
	}

	/**
	 * Notes an event.
	 *
	 * @param string $kind   What happened.
	 * @param string $object What it happened to: a name.
	 * @param array  $more   version, subject, text.
	 */
	public static function record( $kind, $object, array $more = array() ) {
		if ( self::$commands > 0 || ! LHC_State::any_paired() || lhc_is_disabled() ) {
			return;
		}
		LHC_Activity::from_event( (string) $kind, (string) $object, isset( $more['version'] ) ? (string) $more['version'] : '' );
		$user  = function_exists( 'wp_get_current_user' ) ? wp_get_current_user() : null;
		$actor = $user && $user->exists() ? (string) $user->user_login : ( defined( 'WP_CLI' ) && WP_CLI ? 'wp-cli' : '' );
		$entry = array(
			'id'     => strtolower( wp_generate_password( 16, false, false ) ),
			't'      => time(),
			'kind'   => (string) $kind,
			'object' => sanitize_text_field( mb_substr( (string) $object, 0, 150 ) ),
			'actor'  => sanitize_text_field( $actor ),
		);
		foreach ( array(
			'version' => 40,
			'subject' => 200,
		) as $key => $length ) {
			if ( isset( $more[ $key ] ) && '' !== (string) $more[ $key ] ) {
				$entry[ $key ] = sanitize_text_field( mb_substr( (string) $more[ $key ], 0, $length ) );
			}
		}
		if ( isset( $more['text'] ) && '' !== (string) $more['text'] ) {
			$entry['text'] = mb_substr( sanitize_textarea_field( (string) $more['text'] ), 0, self::TEXT );
		}
		$events = self::all();
		array_unshift( $events, $entry );
		self::store( array_slice( $events, 0, self::KEEP ) );
		LHC_Heartbeat::soon();
	}

	/**
	 * The notes, newest first, within the period the log is kept.
	 *
	 * @return array
	 */
	public static function all() {
		$events = get_option( self::OPTION, array() );
		$events = is_array( $events ) ? $events : array();
		$days   = LHC_State::log_days();
		if ( $days > 0 ) {
			$oldest = time() - $days * DAY_IN_SECONDS;
			$events = array_values(
				array_filter(
					$events,
					function ( $entry ) use ( $oldest ) {
						return is_array( $entry ) && isset( $entry['t'] ) && (int) $entry['t'] >= $oldest;
					}
				)
			);
		}
		return $events;
	}

	/**
	 * Stores the notes.
	 *
	 * @param array $events Notes.
	 */
	private static function store( array $events ) {
		if ( false === get_option( self::OPTION, false ) ) {
			add_option( self::OPTION, $events, '', false );
		} else {
			update_option( self::OPTION, $events, false );
		}
	}

	/**
	 * Drops the notes that are older than the log is kept.
	 */
	public static function prune() {
		if ( false !== get_option( self::OPTION, false ) ) {
			self::store( self::all() );
		}
	}

	/**
	 * The notes for the report to the instance of the connection in use. Who made a change is
	 * named only to an instance that may see the users; reported e-mails go to the primary
	 * instance only.
	 *
	 * @return array
	 */
	public static function for_report() {
		$users   = LHC_State::has_cap( 'users' );
		$primary = LHC_State::is_primary();
		$out     = array();
		foreach ( self::all() as $entry ) {
			if ( 'mail' === $entry['kind'] && ! $primary ) {
				continue;
			}
			if ( ! $users ) {
				unset( $entry['actor'] );
			}
			$out[] = $entry;
			if ( count( $out ) >= self::REPORT ) {
				break;
			}
		}
		return $out;
	}

	/* ------------------------------------------------------------------ plugins and themes */

	/**
	 * Name of a plugin by its file.
	 *
	 * @param string $file Plugin file relative to the plugins folder.
	 * @return array name, version.
	 */
	private static function plugin( $file ) {
		$path = WP_PLUGIN_DIR . '/' . $file;
		if ( ! function_exists( 'get_plugin_data' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		$data = is_file( $path ) ? get_plugin_data( $path, false, false ) : array();
		return array(
			'name'    => ! empty( $data['Name'] ) ? (string) $data['Name'] : (string) dirname( $file ),
			'version' => ! empty( $data['Version'] ) ? (string) $data['Version'] : '',
		);
	}

	/**
	 * A plugin was activated.
	 *
	 * @param string $file Plugin file.
	 */
	public static function plugin_activated( $file ) {
		$plugin = self::plugin( $file );
		self::record( 'plugin_activated', $plugin['name'], array( 'version' => $plugin['version'] ) );
	}

	/**
	 * A plugin was deactivated.
	 *
	 * @param string $file Plugin file.
	 */
	public static function plugin_deactivated( $file ) {
		$plugin = self::plugin( $file );
		self::record( 'plugin_deactivated', $plugin['name'], array( 'version' => $plugin['version'] ) );
	}

	/**
	 * A plugin is about to be deleted: its name is still readable.
	 *
	 * @param string $file Plugin file.
	 */
	public static function plugin_leaving( $file ) {
		self::$leaving[ $file ] = self::plugin( $file );
	}

	/**
	 * A plugin was deleted.
	 *
	 * @param string $file    Plugin file.
	 * @param bool   $deleted Whether it worked.
	 */
	public static function plugin_deleted( $file, $deleted ) {
		if ( ! $deleted ) {
			return;
		}
		$plugin = isset( self::$leaving[ $file ] ) ? self::$leaving[ $file ] : array(
			'name'    => (string) dirname( $file ),
			'version' => '',
		);
		self::record( 'plugin_deleted', $plugin['name'], array( 'version' => $plugin['version'] ) );
	}

	/**
	 * Plugins, themes or the core were installed or updated.
	 *
	 * @param object $upgrader Upgrader.
	 * @param array  $extra    type, action, plugins or themes.
	 */
	public static function upgraded( $upgrader, $extra ) {
		$type   = isset( $extra['type'] ) ? (string) $extra['type'] : '';
		$action = isset( $extra['action'] ) ? (string) $extra['action'] : '';
		if ( ! in_array( $action, array( 'install', 'update' ), true ) ) {
			return;
		}
		$done = 'install' === $action ? 'installed' : 'updated';
		if ( 'plugin' === $type ) {
			$files = isset( $extra['plugins'] ) ? (array) $extra['plugins'] : ( isset( $extra['plugin'] ) ? array( $extra['plugin'] ) : array() );
			if ( ! $files && is_object( $upgrader ) && method_exists( $upgrader, 'plugin_info' ) ) {
				$files = array_filter( array( $upgrader->plugin_info() ) );
			}
			wp_clean_plugins_cache( false );
			foreach ( $files as $file ) {
				$plugin = self::plugin( (string) $file );
				self::record( 'plugin_' . $done, $plugin['name'], array( 'version' => $plugin['version'] ) );
			}
		} elseif ( 'theme' === $type ) {
			$themes = isset( $extra['themes'] ) ? (array) $extra['themes'] : ( isset( $extra['theme'] ) ? array( $extra['theme'] ) : array() );
			if ( ! $themes && is_object( $upgrader ) && method_exists( $upgrader, 'theme_info' ) ) {
				$info   = $upgrader->theme_info();
				$themes = $info ? array( $info->get_stylesheet() ) : array();
			}
			wp_clean_themes_cache( false );
			foreach ( $themes as $stylesheet ) {
				$theme = wp_get_theme( (string) $stylesheet );
				self::record( 'theme_' . $done, $theme->exists() ? (string) $theme->get( 'Name' ) : (string) $stylesheet, array( 'version' => $theme->exists() ? (string) $theme->get( 'Version' ) : '' ) );
			}
		} elseif ( 'core' === $type && 'update' === $action ) {
			self::record( 'core_updated', 'WordPress', array( 'version' => self::core_version() ) );
		}
	}

	/**
	 * The version of WordPress as its files say now; the running request still knows the old one.
	 *
	 * @return string
	 */
	private static function core_version() {
		$file = ABSPATH . WPINC . '/version.php';
		if ( ! is_readable( $file ) ) {
			return '';
		}
		$text = (string) file_get_contents( $file ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		return preg_match( '/\$wp_version\s*=\s*\'([^\']+)\'/', $text, $m ) ? $m[1] : '';
	}

	/**
	 * Another theme was chosen.
	 *
	 * @param string $name Name of the new theme.
	 */
	public static function theme_switched( $name ) {
		self::record( 'theme_switched', (string) $name );
	}

	/**
	 * A theme was deleted.
	 *
	 * @param string $stylesheet Theme.
	 * @param bool   $deleted    Whether it worked.
	 */
	public static function theme_deleted( $stylesheet, $deleted ) {
		if ( $deleted ) {
			self::record( 'theme_deleted', (string) $stylesheet );
		}
	}

	/* ------------------------------------------------------------------ administrators */

	/**
	 * Notes that an account became an administrator or stopped being one. The technical users of
	 * Lighthouse are left out.
	 *
	 * @param int  $user_id Account.
	 * @param bool $gained  Became one, or stopped being one.
	 */
	private static function administrator( $user_id, $gained ) {
		$user = get_userdata( $user_id );
		if ( ! $user || LHC_Tech_User::is( $user_id ) || 0 === strpos( (string) $user->user_login, 'lighthouse-service' ) ) {
			return;
		}
		self::record( $gained ? 'admin_added' : 'admin_removed', (string) $user->user_login );
	}

	/**
	 * The role of an account was set.
	 *
	 * @param int      $user_id Account.
	 * @param string   $role    New role.
	 * @param string[] $old     Roles before.
	 */
	public static function role_set( $user_id, $role, $old ) {
		$was = in_array( 'administrator', (array) $old, true );
		if ( 'administrator' === $role && ! $was ) {
			self::administrator( $user_id, true );
		} elseif ( 'administrator' !== $role && $was ) {
			self::administrator( $user_id, false );
		}
	}

	/**
	 * An account got a further role.
	 *
	 * @param int    $user_id Account.
	 * @param string $role    Role.
	 */
	public static function role_added( $user_id, $role ) {
		if ( 'administrator' === $role ) {
			self::administrator( $user_id, true );
		}
	}

	/**
	 * An account lost a role.
	 *
	 * @param int    $user_id Account.
	 * @param string $role    Role.
	 */
	public static function role_removed( $user_id, $role ) {
		if ( 'administrator' === $role ) {
			self::administrator( $user_id, false );
		}
	}

	/**
	 * An account is about to be deleted.
	 *
	 * @param int      $user_id  Account.
	 * @param int|null $reassign Heir of the content.
	 * @param WP_User  $user     Account.
	 */
	public static function user_leaving( $user_id, $reassign = null, $user = null ) {
		$user = $user instanceof WP_User ? $user : get_userdata( $user_id );
		if ( $user && in_array( 'administrator', (array) $user->roles, true ) ) {
			self::administrator( $user_id, false );
		}
	}
}
