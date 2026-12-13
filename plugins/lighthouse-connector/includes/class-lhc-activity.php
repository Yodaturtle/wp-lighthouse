<?php
/**
 * Activity of the site: who did what in WordPress.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Notes what people do on the site – sign-ins, content, media, comments, menus, users, settings,
 * plugins, themes, the file editor and the tools – in a table of the site. Lighthouse fetches the
 * entries after the last one it has; the table only bridges the time until then. Nothing is noted
 * unless a connection holds the capability "activity", and nothing a command of Lighthouse does.
 */
class LHC_Activity {

	const DB_VERSION   = 1;
	const OPTION_DB    = 'lhc_activity_db';
	const OPTION_FAILS = 'lhc_activity_fails';
	const MAX_ROWS     = 50000; // Entries at most.
	const READ_MAX     = 500;   // Entries per answer at most.
	const DATA_MAX     = 4000;  // Characters of the details of an entry at most.
	const DIFF_MAX     = 60000; // Characters of a stored comparison at most.
	const DIFF_LINES   = 20000; // Pieces of a text beyond which no comparison is made.
	const LINE_MAX     = 400;   // Characters per piece of a comparison.
	const FAIL_GAP     = 900;   // Seconds between two entries about failed sign-ins of an account.

	/**
	 * Whether a connection holds the capability, known once per request.
	 *
	 * @var bool|null
	 */
	private static $enabled = null;

	/**
	 * Changes of posts in this request, by id: kind, before, after, meta keys.
	 *
	 * @var array
	 */
	private static $posts = array();

	/**
	 * Settings changed in this request, by option name: old and new value.
	 *
	 * @var array
	 */
	private static $options = array();

	/**
	 * Menus saved in this request, by id.
	 *
	 * @var array
	 */
	private static $menus = array();

	/**
	 * Accounts created in this request; their first role is part of the creation.
	 *
	 * @var int[]
	 */
	private static $created = array();

	/**
	 * Changes of roles in this request, by account: roles before and whether that is exact.
	 *
	 * @var array
	 */
	private static $roles = array();

	/**
	 * Posts created in this request; their first fields are part of the creation.
	 *
	 * @var int[]
	 */
	private static $fresh = array();

	/**
	 * Names of menus and terms about to be deleted, by id.
	 *
	 * @var array
	 */
	private static $leaving = array();

	/**
	 * A file opened in the file editor: path and fingerprint before saving.
	 *
	 * @var array|null
	 */
	private static $edited = null;

	/**
	 * While plugins are activated, deactivated or updated, the settings they write are part of it.
	 *
	 * @var int
	 */
	private static $quiet = 0;

	/**
	 * Name in Lighthouse of whoever opens a backend session from there, attached to the session.
	 *
	 * @var string
	 */
	public static $lighthouse_by = '';

	/**
	 * Whether the shutdown handler is registered.
	 *
	 * @var bool
	 */
	private static $flushing = false;

	/**
	 * Registers the hooks. Each one returns at once when there is nothing to note.
	 */
	public static function init() {
		add_action( 'wp_login', array( __CLASS__, 'signed_in' ), 10, 2 );
		add_action( 'wp_logout', array( __CLASS__, 'signed_out' ) );
		add_action( 'wp_login_failed', array( __CLASS__, 'sign_in_failed' ) );
		add_action( 'after_password_reset', array( __CLASS__, 'password_reset' ) );
		add_action( 'retrieve_password', array( __CLASS__, 'password_requested' ) );
		add_filter( 'attach_session_information', array( __CLASS__, 'session_information' ) );

		add_action( 'user_register', array( __CLASS__, 'user_created' ) );
		add_action( 'profile_update', array( __CLASS__, 'user_changed' ), 10, 2 );
		add_action( 'set_user_role', array( __CLASS__, 'role_set' ), 10, 3 );
		add_action( 'add_user_role', array( __CLASS__, 'role_added' ), 10, 2 );
		add_action( 'remove_user_role', array( __CLASS__, 'role_removed' ), 10, 2 );
		add_action( 'delete_user', array( __CLASS__, 'user_deleted' ), 10, 3 );
		add_action( 'wp_create_application_password', array( __CLASS__, 'app_password_created' ), 10, 2 );
		add_action( 'wp_delete_application_password', array( __CLASS__, 'app_password_deleted' ), 10, 2 );

		add_action( 'post_updated', array( __CLASS__, 'post_updated' ), 20, 3 );
		add_action( 'wp_insert_post', array( __CLASS__, 'post_inserted' ), 20, 3 );
		add_action( 'transition_post_status', array( __CLASS__, 'status_changed' ), 10, 3 );
		add_action( 'before_delete_post', array( __CLASS__, 'post_deleted' ), 10, 2 );
		add_action( 'added_post_meta', array( __CLASS__, 'meta_changed' ), 10, 3 );
		add_action( 'updated_post_meta', array( __CLASS__, 'meta_changed' ), 10, 3 );
		add_action( 'deleted_post_meta', array( __CLASS__, 'meta_changed' ), 10, 3 );
		add_action( 'created_term', array( __CLASS__, 'term_created' ), 10, 3 );
		add_action( 'edited_term', array( __CLASS__, 'term_changed' ), 10, 3 );
		add_action( 'pre_delete_term', array( __CLASS__, 'term_leaving' ), 10, 2 );
		add_action( 'delete_term', array( __CLASS__, 'term_deleted' ), 10, 4 );
		add_action( 'wp_create_nav_menu', array( __CLASS__, 'menu_created' ) );
		add_action( 'wp_update_nav_menu', array( __CLASS__, 'menu_saved' ) );
		add_action( 'wp_delete_nav_menu', array( __CLASS__, 'menu_deleted' ) );

		add_action( 'add_attachment', array( __CLASS__, 'media_added' ) );
		add_action( 'attachment_updated', array( __CLASS__, 'media_changed' ), 10, 3 );
		add_action( 'delete_attachment', array( __CLASS__, 'media_deleted' ) );

		add_action( 'transition_comment_status', array( __CLASS__, 'comment_status' ), 10, 3 );
		add_action( 'edit_comment', array( __CLASS__, 'comment_edited' ) );
		add_action( 'delete_comment', array( __CLASS__, 'comment_deleted' ), 10, 2 );

		add_action( 'updated_option', array( __CLASS__, 'option_changed' ), 10, 3 );
		add_action( 'added_option', array( __CLASS__, 'option_added' ), 10, 2 );
		add_action( 'deleted_option', array( __CLASS__, 'option_deleted' ) );
		add_action( 'customize_save_after', array( __CLASS__, 'customizer_saved' ) );
		add_action( 'activate_plugin', array( __CLASS__, 'hush' ) );
		add_action( 'activated_plugin', array( __CLASS__, 'unhush' ) );
		add_action( 'deactivate_plugin', array( __CLASS__, 'hush' ) );
		add_action( 'deactivated_plugin', array( __CLASS__, 'unhush' ) );
		add_filter( 'upgrader_pre_install', array( __CLASS__, 'hush_filter' ) );
		add_action( 'upgrader_process_complete', array( __CLASS__, 'unhush' ) );

		add_action( 'wp_ajax_edit-theme-plugin-file', array( __CLASS__, 'file_editing' ), 0 );
		add_action( 'export_wp', array( __CLASS__, 'exported' ) );
		add_action( 'import_start', array( __CLASS__, 'imported' ) );
		add_action( 'wp_privacy_personal_data_export_file_created', array( __CLASS__, 'privacy_exported' ), 10, 4 );
		add_action( 'wp_privacy_personal_data_erased', array( __CLASS__, 'privacy_erased' ) );
	}

	/* ------------------------------------------------------------------ table */

	/**
	 * Name of the table.
	 *
	 * @return string
	 */
	public static function table() {
		global $wpdb;
		return $wpdb->prefix . 'lhc_activity';
	}

	/**
	 * Whether a connection holds the capability "activity".
	 *
	 * @return bool
	 */
	public static function enabled() {
		if ( null === self::$enabled ) {
			self::$enabled = false;
			if ( ! lhc_is_disabled() ) {
				foreach ( LHC_State::paired_slots( true ) as $slot ) {
					if ( LHC_State::in_slot(
						$slot,
						function () {
							return LHC_State::has_cap( 'activity' );
						}
					) ) {
						self::$enabled = true;
						break;
					}
				}
			}
		}
		return self::$enabled;
	}

	/**
	 * Forgets whether a connection holds the capability, after the capabilities changed.
	 */
	public static function recheck() {
		self::$enabled = null;
	}

	/**
	 * Creates or updates the table when its layout is not current.
	 *
	 * @return bool Whether the table is there.
	 */
	public static function ensure_table() {
		if ( (int) get_option( self::OPTION_DB, 0 ) === self::DB_VERSION ) {
			return true;
		}
		global $wpdb;
		require_once ABSPATH . 'wp-admin/includes/upgrade.php';
		$table   = self::table();
		$charset = $wpdb->get_charset_collate();
		dbDelta(
			"CREATE TABLE {$table} (
  id bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  t int(10) unsigned NOT NULL,
  kind varchar(40) NOT NULL,
  cat varchar(20) NOT NULL,
  actor varchar(60) NOT NULL DEFAULT '',
  actor_id bigint(20) unsigned NOT NULL DEFAULT 0,
  via varchar(20) NOT NULL DEFAULT '',
  object_type varchar(40) NOT NULL DEFAULT '',
  object_id bigint(20) unsigned NOT NULL DEFAULT 0,
  object varchar(200) NOT NULL DEFAULT '',
  data text NOT NULL,
  diff mediumtext NULL,
  PRIMARY KEY  (id),
  KEY t (t)
) {$charset};"
		);
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching -- checks the table just created.
		$there = $wpdb->get_var( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $table ) ) ) === $table;
		if ( $there ) {
			update_option( self::OPTION_DB, self::DB_VERSION, false );
		}
		return $there;
	}

	/**
	 * Removes the table and what belongs to it.
	 */
	public static function drop() {
		global $wpdb;
		$table = self::table();
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.DirectDatabaseQuery.SchemaChange,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
		$wpdb->query( "DROP TABLE IF EXISTS {$table}" );
		delete_option( self::OPTION_DB );
		delete_option( self::OPTION_FAILS );
	}

	/**
	 * Days the entries stay on the site; 0 keeps them for good.
	 *
	 * @return int
	 */
	public static function days() {
		$days = (int) LHC_State::g( 'activity_days' );
		return 0 === $days || ( $days >= LHC_State::LOG_DAYS_MIN && $days <= LHC_State::LOG_DAYS_MAX ) ? $days : (int) LHC_State::GLOBAL_DEFAULTS['activity_days'];
	}

	/**
	 * Drops entries older than the period and beyond the limit; failed sign-ins that were not
	 * noted yet are noted now.
	 */
	public static function prune() {
		if ( (int) get_option( self::OPTION_DB, 0 ) !== self::DB_VERSION ) {
			return;
		}
		self::flush_fails();
		global $wpdb;
		$table = self::table();
		$days  = self::days();
		if ( $days > 0 ) {
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
			$wpdb->query( $wpdb->prepare( "DELETE FROM {$table} WHERE t < %d", time() - $days * DAY_IN_SECONDS ) );
		}
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
		$head = (int) $wpdb->get_var( "SELECT MAX(id) FROM {$table}" );
		if ( $head > self::MAX_ROWS ) {
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
			$wpdb->query( $wpdb->prepare( "DELETE FROM {$table} WHERE id <= %d", $head - self::MAX_ROWS ) );
		}
	}

	/* ------------------------------------------------------------------ noting */

	/**
	 * Whether nothing is to be noted right now.
	 *
	 * @return bool
	 */
	private static function silent() {
		return LHC_Events::in_command() || ! self::enabled();
	}

	/**
	 * Whether somebody is signed in. Settings and posts can change while plugins load, before
	 * WordPress knows the current user.
	 *
	 * @return bool
	 */
	private static function someone_signed_in() {
		return function_exists( 'is_user_logged_in' ) && did_action( 'plugins_loaded' ) && is_user_logged_in();
	}

	/**
	 * Whether the signed-in person holds a capability.
	 *
	 * @param string $cap  Capability.
	 * @param mixed  ...$args Object of the capability.
	 * @return bool
	 */
	private static function may( $cap, ...$args ) {
		return self::someone_signed_in() && current_user_can( $cap, ...$args );
	}

	/**
	 * How the request came: backend, REST API, XML-RPC, command line, schedule, application
	 * password or a session opened from Lighthouse.
	 *
	 * @return string
	 */
	private static function via() {
		if ( defined( 'WP_CLI' ) && WP_CLI ) {
			return 'cli';
		}
		if ( function_exists( 'wp_doing_cron' ) && wp_doing_cron() ) {
			return 'cron';
		}
		if ( '' !== self::session_by() ) {
			return 'lighthouse';
		}
		if ( function_exists( 'rest_get_authenticated_app_password' ) && null !== rest_get_authenticated_app_password() ) {
			return 'app';
		}
		if ( defined( 'XMLRPC_REQUEST' ) && XMLRPC_REQUEST ) {
			return 'xmlrpc';
		}
		if ( defined( 'REST_REQUEST' ) && REST_REQUEST ) {
			return 'rest';
		}
		return 'web';
	}

	/**
	 * The person in Lighthouse who opened the session in use, if it was opened from there.
	 *
	 * @return string
	 */
	private static function session_by() {
		$user_id = get_current_user_id();
		$token   = function_exists( 'wp_get_session_token' ) ? wp_get_session_token() : '';
		if ( ! $user_id || '' === $token ) {
			return '';
		}
		$session = WP_Session_Tokens::get_instance( $user_id )->get( $token );
		return is_array( $session ) && ! empty( $session['lhc_by'] ) ? (string) $session['lhc_by'] : '';
	}

	/**
	 * Marks a session opened from Lighthouse with the name of the person there.
	 *
	 * @param array $session Information stored with the session.
	 * @return array
	 */
	public static function session_information( $session ) {
		if ( '' !== self::$lighthouse_by && is_array( $session ) ) {
			$session['lhc_by'] = sanitize_text_field( mb_substr( self::$lighthouse_by, 0, 120 ) );
		}
		return $session;
	}

	/**
	 * Notes an entry.
	 *
	 * @param string $kind   What happened.
	 * @param string $cat    Area: login, content, media, comments, users, settings, extensions, core, files, tools.
	 * @param string $name   Name of what it happened to.
	 * @param array  $more   object_type, object_id, data, diff, actor (WP_User or login), via.
	 * @return int Id of the entry, 0 when nothing was noted.
	 */
	public static function note( $kind, $cat, $name, array $more = array() ) {
		if ( self::silent() || ! self::ensure_table() ) {
			return 0;
		}
		$user = isset( $more['actor'] ) ? $more['actor'] : ( function_exists( 'wp_get_current_user' ) ? wp_get_current_user() : null );
		if ( is_string( $user ) ) {
			$login = $user;
			$uid   = 0;
		} else {
			$login = $user instanceof WP_User && $user->exists() ? (string) $user->user_login : '';
			$uid   = $user instanceof WP_User && $user->exists() ? (int) $user->ID : 0;
		}
		if ( '' === $login && defined( 'WP_CLI' ) && WP_CLI ) {
			$login = 'wp-cli';
		}
		$data = isset( $more['data'] ) && is_array( $more['data'] ) ? $more['data'] : array();
		$by   = self::session_by();
		if ( '' !== $by && ! isset( $data['by'] ) ) {
			$data['by'] = $by;
		}
		$json = (string) wp_json_encode( self::clip( $data ) );
		if ( strlen( $json ) > self::DATA_MAX ) {
			$json = (string) wp_json_encode( array( 'clipped' => true ) );
		}
		global $wpdb;
		$row     = array(
			't'           => time(),
			'kind'        => substr( (string) $kind, 0, 40 ),
			'cat'         => substr( (string) $cat, 0, 20 ),
			'actor'       => mb_substr( sanitize_text_field( $login ), 0, 60 ),
			'actor_id'    => $uid,
			'via'         => isset( $more['via'] ) ? (string) $more['via'] : self::via(),
			'object_type' => isset( $more['object_type'] ) ? substr( sanitize_key( (string) $more['object_type'] ), 0, 40 ) : '',
			'object_id'   => isset( $more['object_id'] ) ? absint( $more['object_id'] ) : 0,
			'object'      => mb_substr( sanitize_text_field( wp_strip_all_tags( (string) $name ) ), 0, 200 ),
			'data'        => $json,
		);
		$formats = array( '%d', '%s', '%s', '%s', '%d', '%s', '%s', '%d', '%s', '%s' );
		if ( isset( $more['diff'] ) && '' !== (string) $more['diff'] ) {
			$row['diff'] = (string) $more['diff'];
			$formats[]   = '%s';
		}
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery -- own table.
		if ( false === $wpdb->insert( self::table(), $row, $formats ) ) {
			return 0;
		}
		LHC_Heartbeat::activity_soon();
		return (int) $wpdb->insert_id;
	}

	/**
	 * Bounds the texts of the details of an entry.
	 *
	 * @param mixed $value Details.
	 * @param int   $depth Nesting.
	 * @return mixed
	 */
	private static function clip( $value, $depth = 0 ) {
		if ( is_array( $value ) ) {
			if ( $depth > 3 ) {
				return array();
			}
			$out = array();
			foreach ( array_slice( $value, 0, 40, true ) as $key => $item ) {
				$out[ is_int( $key ) ? $key : substr( (string) $key, 0, 60 ) ] = self::clip( $item, $depth + 1 );
			}
			return $out;
		}
		if ( is_bool( $value ) || is_int( $value ) || is_float( $value ) || null === $value ) {
			return $value;
		}
		$text = (string) $value;
		return mb_strlen( $text ) > 200 ? mb_substr( $text, 0, 200 ) . '…' : $text;
	}

	/**
	 * Notes what was gathered during the request: posts, settings, menus, the file editor.
	 */
	public static function flush() {
		$posts         = self::$posts;
		$options       = self::$options;
		$menus         = self::$menus;
		$edited        = self::$edited;
		$roles         = self::$roles;
		self::$roles   = array();
		self::$posts   = array();
		self::$options = array();
		self::$menus   = array();
		self::$edited  = null;
		foreach ( $posts as $entry ) {
			self::note_post( $entry );
		}
		foreach ( $roles as $user_id => $change ) {
			self::note_roles( $user_id, $change );
		}
		if ( $options ) {
			self::note_settings( $options );
		}
		foreach ( $menus as $menu_id => $name ) {
			if ( false === $name ) {
				continue;
			}
			self::note(
				'menu_saved',
				'content',
				$name,
				array(
					'object_type' => 'nav_menu',
					'object_id'   => $menu_id,
				)
			);
		}
		if ( $edited ) {
			clearstatcache( true, $edited['path'] );
			$now = is_file( $edited['path'] ) ? (string) md5_file( $edited['path'] ) : '';
			if ( '' !== $now && $now !== $edited['hash'] ) {
				self::note(
					'file_edited',
					'files',
					$edited['file'],
					array(
						'object_type' => $edited['kind'],
						'data'        => array( 'owner' => $edited['owner'] ),
					)
				);
			}
		}
	}

	/**
	 * Notes at the end of the request what was gathered.
	 */
	private static function later() {
		if ( ! self::$flushing ) {
			self::$flushing = true;
			add_action( 'shutdown', array( __CLASS__, 'flush' ), 0 );
		}
	}

	/* ------------------------------------------------------------------ sign-ins */

	/**
	 * Somebody signed in.
	 *
	 * @param string  $login Login.
	 * @param WP_User $user  Account.
	 */
	public static function signed_in( $login, $user = null ) {
		if ( ! $user instanceof WP_User ) {
			$user = get_user_by( 'login', $login );
		}
		if ( ! $user || LHC_Tech_User::is( $user->ID ) ) {
			return;
		}
		self::note(
			'login',
			'login',
			$user->user_login,
			array(
				'actor'       => $user,
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'via'         => defined( 'XMLRPC_REQUEST' ) && XMLRPC_REQUEST ? 'xmlrpc' : 'web',
			)
		);
	}

	/**
	 * Somebody opened a backend session from Lighthouse.
	 *
	 * @param WP_User $user  Account of the session.
	 * @param string  $by    Name of the person in Lighthouse.
	 * @param bool    $embed Whether the backend opens inside Lighthouse.
	 */
	public static function signed_in_from_lighthouse( $user, $by, $embed ) {
		if ( ! $user instanceof WP_User ) {
			return;
		}
		self::note(
			'login',
			'login',
			$user->user_login,
			array(
				'actor'       => $user,
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'via'         => 'lighthouse',
				'data'        => array(
					'by'    => (string) $by,
					'embed' => (bool) $embed,
				),
			)
		);
	}

	/**
	 * Somebody signed out.
	 *
	 * @param int $user_id Account.
	 */
	public static function signed_out( $user_id = 0 ) {
		$user = get_userdata( $user_id ? (int) $user_id : get_current_user_id() );
		if ( ! $user || LHC_Tech_User::is( $user->ID ) ) {
			return;
		}
		self::note(
			'logout',
			'login',
			$user->user_login,
			array(
				'actor'       => $user,
				'object_type' => 'user',
				'object_id'   => $user->ID,
			)
		);
	}

	/**
	 * A sign-in failed. Only attempts for accounts that exist are noted, and for each account at
	 * most one entry per quarter of an hour that counts the attempts since the last one.
	 *
	 * @param string $login Entered login or e-mail address.
	 */
	public static function sign_in_failed( $login ) {
		if ( self::silent() ) {
			return;
		}
		$user = get_user_by( 'login', (string) $login );
		if ( ! $user && is_email( (string) $login ) ) {
			$user = get_user_by( 'email', (string) $login );
		}
		if ( ! $user ) {
			return;
		}
		$fails = get_option( self::OPTION_FAILS, array() );
		$fails = is_array( $fails ) ? $fails : array();
		$id    = (int) $user->ID;
		$entry = isset( $fails[ $id ] ) && is_array( $fails[ $id ] ) ? $fails[ $id ] : array(
			't' => 0,
			'n' => 0,
		);
		++$entry['n'];
		if ( time() - (int) $entry['t'] >= self::FAIL_GAP ) {
			self::note_fail( $user, (int) $entry['n'] );
			$entry = array(
				't' => time(),
				'n' => 0,
			);
		}
		$fails[ $id ] = $entry;
		self::put_fails( $fails );
	}

	/**
	 * Notes failed sign-ins of an account.
	 *
	 * @param WP_User $user  Account.
	 * @param int     $count Attempts.
	 */
	private static function note_fail( $user, $count ) {
		self::note(
			'login_failed',
			'login',
			$user->user_login,
			array(
				'actor'       => '',
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'data'        => array( 'count' => $count ),
			)
		);
	}

	/**
	 * Notes failed sign-ins that waited for the next attempt longer than the gap.
	 */
	private static function flush_fails() {
		$fails = get_option( self::OPTION_FAILS, array() );
		if ( ! is_array( $fails ) || ! $fails ) {
			return;
		}
		foreach ( $fails as $id => $entry ) {
			if ( ! is_array( $entry ) || time() - (int) $entry['t'] < self::FAIL_GAP ) {
				continue;
			}
			$user = get_userdata( (int) $id );
			if ( $user && (int) $entry['n'] > 0 ) {
				self::note_fail( $user, (int) $entry['n'] );
			}
			unset( $fails[ $id ] );
		}
		self::put_fails( $fails );
	}

	/**
	 * Stores the counters of failed sign-ins.
	 *
	 * @param array $fails Counters by account.
	 */
	private static function put_fails( array $fails ) {
		if ( ! $fails ) {
			delete_option( self::OPTION_FAILS );
		} elseif ( false === get_option( self::OPTION_FAILS, false ) ) {
			add_option( self::OPTION_FAILS, $fails, '', false );
		} else {
			update_option( self::OPTION_FAILS, $fails, false );
		}
	}

	/**
	 * Somebody set a new password with a reset link.
	 *
	 * @param WP_User $user Account.
	 */
	public static function password_reset( $user ) {
		if ( $user instanceof WP_User ) {
			self::note(
				'password_reset',
				'login',
				$user->user_login,
				array(
					'actor'       => $user,
					'object_type' => 'user',
					'object_id'   => $user->ID,
				)
			);
		}
	}

	/**
	 * A reset link was requested for an account.
	 *
	 * @param string $login Login.
	 */
	public static function password_requested( $login ) {
		$user = get_user_by( 'login', (string) $login );
		if ( $user ) {
			self::note(
				'password_reset_requested',
				'login',
				$user->user_login,
				array(
					'object_type' => 'user',
					'object_id'   => $user->ID,
				)
			);
		}
	}

	/* ------------------------------------------------------------------ users */

	/**
	 * Whether an account is a technical user of Lighthouse.
	 *
	 * @param WP_User|false $user Account.
	 * @return bool
	 */
	private static function technical( $user ) {
		return ! $user || LHC_Tech_User::is( $user->ID ) || 0 === strpos( (string) $user->user_login, 'lighthouse-service' );
	}

	/**
	 * An account was created.
	 *
	 * @param int $user_id Account.
	 */
	public static function user_created( $user_id ) {
		$user = get_userdata( $user_id );
		if ( self::technical( $user ) ) {
			return;
		}
		self::$created[] = (int) $user_id;
		self::note(
			'user_created',
			'users',
			$user->user_login,
			array(
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'data'        => array( 'roles' => array_values( (array) $user->roles ) ),
			)
		);
	}

	/**
	 * An account was changed: e-mail address, name, address of the website, password.
	 *
	 * @param int     $user_id Account.
	 * @param WP_User $old     Account before.
	 */
	public static function user_changed( $user_id, $old = null ) {
		$user = get_userdata( $user_id );
		if ( self::technical( $user ) || ! $old instanceof WP_User || in_array( (int) $user_id, self::$created, true ) ) {
			return;
		}
		$changes = array();
		foreach ( array(
			'user_email'    => 'email',
			'display_name'  => 'display_name',
			'user_url'      => 'url',
			'user_nicename' => 'nicename',
		) as $field => $name ) {
			if ( (string) $old->$field !== (string) $user->$field ) {
				$changes[ $name ] = array(
					'from' => (string) $old->$field,
					'to'   => (string) $user->$field,
				);
			}
		}
		if ( (string) $old->user_pass !== (string) $user->user_pass ) {
			$changes['password'] = true;
		}
		if ( $changes ) {
			self::note(
				'user_changed',
				'users',
				$user->user_login,
				array(
					'object_type' => 'user',
					'object_id'   => $user->ID,
					'data'        => array( 'changes' => $changes ),
				)
			);
		}
	}

	/**
	 * Remembers a change of roles for the entry at the end of the request. WordPress announces
	 * one change of a role in up to three steps; only the role set says exactly what was before.
	 *
	 * @param int      $user_id Account.
	 * @param string[] $from    Roles before, as far as known.
	 * @param bool     $exact   Whether $from is what the account had before the request.
	 */
	private static function roles( $user_id, array $from, $exact ) {
		$id = (int) $user_id;
		if ( self::silent() || in_array( $id, self::$created, true ) ) {
			return;
		}
		if ( ! isset( self::$roles[ $id ] ) || ( $exact && ! self::$roles[ $id ]['exact'] ) ) {
			self::$roles[ $id ] = array(
				'from'  => $from,
				'exact' => (bool) $exact,
			);
		}
		self::later();
	}

	/**
	 * Notes the change of roles of an account gathered during the request.
	 *
	 * @param int   $user_id Account.
	 * @param array $change  from.
	 */
	private static function note_roles( $user_id, array $change ) {
		clean_user_cache( $user_id );
		$user = get_userdata( $user_id );
		if ( self::technical( $user ) ) {
			return;
		}
		$from = array_values( array_unique( array_filter( (array) $change['from'] ) ) );
		$to   = array_values( array_unique( array_filter( (array) $user->roles ) ) );
		// The first role of a new account is part of its creation, which WordPress announces after it.
		if ( ! $from && strtotime( $user->user_registered . ' UTC' ) >= time() - MINUTE_IN_SECONDS ) {
			return;
		}
		sort( $from );
		sort( $to );
		if ( $from === $to ) {
			return;
		}
		self::note(
			'role_changed',
			'users',
			$user->user_login,
			array(
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'data'        => array(
					'from' => $from,
					'to'   => $to,
				),
			)
		);
	}

	/**
	 * The role of an account was set.
	 *
	 * @param int      $user_id Account.
	 * @param string   $role    New role.
	 * @param string[] $old     Roles before.
	 */
	public static function role_set( $user_id, $role, $old = array() ) {
		self::roles( $user_id, (array) $old, true );
	}

	/**
	 * An account got a further role.
	 *
	 * @param int    $user_id Account.
	 * @param string $role    Role.
	 */
	public static function role_added( $user_id, $role ) {
		$user = get_userdata( $user_id );
		if ( $user ) {
			self::roles( $user_id, array_diff( array_values( (array) $user->roles ), array( (string) $role ) ), false );
		}
	}

	/**
	 * An account lost a role.
	 *
	 * @param int    $user_id Account.
	 * @param string $role    Role.
	 */
	public static function role_removed( $user_id, $role ) {
		$user = get_userdata( $user_id );
		if ( $user ) {
			self::roles( $user_id, array_merge( array_values( (array) $user->roles ), array( (string) $role ) ), false );
		}
	}

	/**
	 * An account is about to be deleted.
	 *
	 * @param int      $user_id  Account.
	 * @param int|null $reassign Account that takes over the content.
	 * @param WP_User  $user     Account.
	 */
	public static function user_deleted( $user_id, $reassign = null, $user = null ) {
		$user = $user instanceof WP_User ? $user : get_userdata( $user_id );
		if ( self::technical( $user ) ) {
			return;
		}
		$heir = $reassign ? get_userdata( (int) $reassign ) : false;
		self::note(
			'user_deleted',
			'users',
			$user->user_login,
			array(
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'data'        => array(
					'roles'    => array_values( (array) $user->roles ),
					'reassign' => $heir ? (string) $heir->user_login : '',
				),
			)
		);
	}

	/**
	 * An application password was created.
	 *
	 * @param int   $user_id Account.
	 * @param array $item    Name and details of the password.
	 */
	public static function app_password_created( $user_id, $item ) {
		self::app_password( 'app_password_created', $user_id, $item );
	}

	/**
	 * An application password was deleted.
	 *
	 * @param int   $user_id Account.
	 * @param array $item    Name and details of the password.
	 */
	public static function app_password_deleted( $user_id, $item ) {
		self::app_password( 'app_password_deleted', $user_id, $item );
	}

	/**
	 * Notes a change of the application passwords of an account.
	 *
	 * @param string $kind    What happened.
	 * @param int    $user_id Account.
	 * @param array  $item    Name and details of the password.
	 */
	private static function app_password( $kind, $user_id, $item ) {
		$user = get_userdata( $user_id );
		if ( self::technical( $user ) ) {
			return;
		}
		self::note(
			$kind,
			'users',
			$user->user_login,
			array(
				'object_type' => 'user',
				'object_id'   => $user->ID,
				'data'        => array( 'name' => is_array( $item ) && isset( $item['name'] ) ? (string) $item['name'] : '' ),
			)
		);
	}

	/* ------------------------------------------------------------------ content */

	/**
	 * Types of posts that are not content somebody edits, or whose entries would only crowd the log.
	 *
	 * @return string[]
	 */
	private static function skipped_types() {
		$types = array( 'revision', 'nav_menu_item', 'customize_changeset', 'oembed_cache', 'user_request', 'scheduled-action', 'shop_order', 'shop_order_refund', 'shop_order_placehold', 'shop_subscription', 'wp_font_face', 'wp_font_family', 'attachment' );
		/**
		 * Types of posts the activity log leaves out.
		 *
		 * @param string[] $types Post types.
		 */
		return (array) apply_filters( 'lighthouse_activity_skip_post_types', $types );
	}

	/**
	 * Whether a change of a post is to be noted: a real type, not an automatic save, and made by a
	 * person, on the command line or (for publishing on schedule) by WordPress itself.
	 *
	 * @param WP_Post $post Post.
	 * @return bool
	 */
	private static function counts( $post ) {
		if ( ! $post instanceof WP_Post || self::silent() ) {
			return false;
		}
		if ( in_array( $post->post_type, self::skipped_types(), true ) || 'auto-draft' === $post->post_status ) {
			return false;
		}
		if ( ( defined( 'DOING_AUTOSAVE' ) && DOING_AUTOSAVE ) || wp_is_post_autosave( $post ) || wp_is_post_revision( $post ) ) {
			return false;
		}
		return self::someone_signed_in() || ( defined( 'WP_CLI' ) && WP_CLI );
	}

	/**
	 * Name of a type of post.
	 *
	 * @param string $type Post type.
	 * @return string
	 */
	private static function type_label( $type ) {
		$object = get_post_type_object( $type );
		return $object && isset( $object->labels->singular_name ) ? (string) $object->labels->singular_name : (string) $type;
	}

	/**
	 * A post was saved.
	 *
	 * @param int     $post_id Post.
	 * @param WP_Post $after   Post after.
	 * @param WP_Post $before  Post before.
	 */
	public static function post_updated( $post_id, $after, $before ) {
		if ( ! self::counts( $after ) || ! $before instanceof WP_Post ) {
			return;
		}
		$id = (int) $post_id;
		if ( ! isset( self::$posts[ $id ] ) ) {
			self::$posts[ $id ] = array(
				'before' => $before,
				'meta'   => array(),
			);
		}
		self::$posts[ $id ]['after'] = $after;
		self::later();
	}

	/**
	 * A post was created directly, without a draft the editor opened first.
	 *
	 * @param int     $post_id Post.
	 * @param WP_Post $post    Post.
	 * @param bool    $update  Whether an existing post was saved.
	 */
	public static function post_inserted( $post_id, $post, $update ) {
		if ( $update || ! self::counts( $post ) ) {
			return;
		}
		self::$fresh[] = (int) $post_id;
		self::note(
			'post_created',
			'content',
			$post->post_title,
			array(
				'object_type' => $post->post_type,
				'object_id'   => $post->ID,
				'data'        => array(
					'type'   => self::type_label( $post->post_type ),
					'status' => array(
						'from' => '',
						'to'   => (string) $post->post_status,
					),
				),
			)
		);
	}

	/**
	 * A post changed its status without being saved through the editor: publishing on schedule.
	 *
	 * @param string  $new_status New status.
	 * @param string  $old_status Old status.
	 * @param WP_Post $post       Post.
	 */
	public static function status_changed( $new_status, $old_status, $post ) {
		if ( 'future' !== $old_status || 'publish' !== $new_status || ! function_exists( 'wp_doing_cron' ) || ! wp_doing_cron() ) {
			return;
		}
		if ( ! $post instanceof WP_Post || self::silent() || in_array( $post->post_type, self::skipped_types(), true ) ) {
			return;
		}
		self::note(
			'post_published',
			'content',
			$post->post_title,
			array(
				'object_type' => $post->post_type,
				'object_id'   => $post->ID,
				'data'        => array(
					'type'      => self::type_label( $post->post_type ),
					'scheduled' => true,
				),
			)
		);
	}

	/**
	 * A post is about to be deleted for good.
	 *
	 * @param int     $post_id Post.
	 * @param WP_Post $post    Post.
	 */
	public static function post_deleted( $post_id, $post = null ) {
		$post = $post instanceof WP_Post ? $post : get_post( $post_id );
		if ( ! self::counts( $post ) ) {
			return;
		}
		unset( self::$posts[ (int) $post_id ] );
		self::note(
			'post_deleted',
			'content',
			$post->post_title,
			array(
				'object_type' => $post->post_type,
				'object_id'   => $post->ID,
				'data'        => array( 'type' => self::type_label( $post->post_type ) ),
			)
		);
	}

	/**
	 * Meta keys whose changes say nothing about the content.
	 *
	 * @return string[]
	 */
	private static function quiet_meta() {
		return array( '_edit_lock', '_edit_last', '_wp_old_slug', '_wp_old_date', '_encloseme', '_pingme', '_wp_trash_meta_status', '_wp_trash_meta_time', '_wp_trash_meta_comments_status', '_wp_desired_post_slug', '_wp_attachment_metadata', '_wp_attached_file', '_wp_attachment_backup_sizes' );
	}

	/**
	 * A field of a post was added, changed or deleted. Fields count when the post is saved in the
	 * same request, or when somebody who may edit the post changes them in the backend or through
	 * the REST API; counters that change while visitors read are left out.
	 *
	 * @param int|int[] $meta_id   Field.
	 * @param int       $object_id Post.
	 * @param string    $meta_key  Name of the field.
	 */
	public static function meta_changed( $meta_id, $object_id, $meta_key ) {
		$id  = (int) $object_id;
		$key = (string) $meta_key;
		if ( in_array( $key, self::quiet_meta(), true ) || in_array( $id, self::$fresh, true ) || ! self::someone_signed_in() || self::silent() ) {
			return;
		}
		if ( ! isset( self::$posts[ $id ] ) ) {
			$post   = get_post( $id );
			$method = isset( $_SERVER['REQUEST_METHOD'] ) ? strtoupper( sanitize_key( wp_unslash( $_SERVER['REQUEST_METHOD'] ) ) ) : 'GET';
			$editor = ( is_admin() || ( defined( 'REST_REQUEST' ) && REST_REQUEST ) ) && 'GET' !== $method;
			if ( ! $editor || ! $post || ! self::may( 'edit_post', $id ) ) {
				return;
			}
			if ( 'attachment' !== $post->post_type && ! self::counts( $post ) ) {
				return;
			}
			self::$posts[ $id ] = array(
				'before' => $post,
				'after'  => $post,
				'meta'   => array(),
			);
			self::later();
		}
		if ( count( self::$posts[ $id ]['meta'] ) < 20 && ! in_array( $key, self::$posts[ $id ]['meta'], true ) ) {
			self::$posts[ $id ]['meta'][] = $key;
		}
	}

	/**
	 * Notes the changes of a post gathered during the request.
	 *
	 * @param array $entry before, after, meta.
	 */
	private static function note_post( array $entry ) {
		$before = $entry['before'];
		$after  = isset( $entry['after'] ) ? $entry['after'] : $before;
		$fresh  = get_post( $after->ID );
		if ( $fresh instanceof WP_Post ) {
			$after = $fresh;
		}
		$media  = 'attachment' === $after->post_type;
		$fields = array();
		$data   = array( 'type' => self::type_label( $after->post_type ) );
		foreach ( array(
			'post_title'     => 'title',
			'post_excerpt'   => 'excerpt',
			'post_status'    => 'status',
			'post_name'      => 'slug',
			'post_author'    => 'author',
			'post_parent'    => 'parent',
			'menu_order'     => 'order',
			'comment_status' => 'comments',
			'post_date'      => 'date',
		) as $field => $name ) {
			if ( (string) $before->$field !== (string) $after->$field ) {
				$fields[] = $name;
			}
		}
		$content = (string) $before->post_content !== (string) $after->post_content;
		if ( $content ) {
			$fields[] = $media ? 'description' : 'content';
		}
		if ( (string) $before->post_password !== (string) $after->post_password ) {
			$fields[] = 'password';
		}
		foreach ( $entry['meta'] as $key ) {
			if ( '_thumbnail_id' === $key ) {
				$fields[] = 'thumbnail';
			} elseif ( '_wp_page_template' === $key ) {
				$fields[] = 'template';
			} elseif ( '_wp_attachment_image_alt' === $key ) {
				$fields[] = 'alt';
			} else {
				$data['meta'][] = $key;
			}
		}
		$fields = array_values( array_unique( $fields ) );
		if ( ! $fields && empty( $data['meta'] ) ) {
			return;
		}
		$data['fields'] = $fields;
		if ( in_array( 'title', $fields, true ) ) {
			$data['title'] = array(
				'from' => (string) $before->post_title,
				'to'   => (string) $after->post_title,
			);
		}
		if ( in_array( 'status', $fields, true ) ) {
			$data['status'] = array(
				'from' => (string) $before->post_status,
				'to'   => (string) $after->post_status,
			);
		}
		if ( in_array( 'slug', $fields, true ) && 'auto-draft' !== $before->post_status ) {
			$data['slug'] = array(
				'from' => (string) $before->post_name,
				'to'   => (string) $after->post_name,
			);
		}
		if ( in_array( 'author', $fields, true ) ) {
			$from           = get_userdata( (int) $before->post_author );
			$to             = get_userdata( (int) $after->post_author );
			$data['author'] = array(
				'from' => $from ? (string) $from->user_login : '',
				'to'   => $to ? (string) $to->user_login : '',
			);
		}
		$kind = $media ? 'media_changed' : self::post_kind( (string) $before->post_status, (string) $after->post_status );
		$diff = '';
		if ( $content && 'post_created' !== $kind ) {
			$diff = self::compare( (string) $before->post_content, (string) $after->post_content );
		}
		if ( 'post_created' === $kind ) {
			$data['fields'] = array();
			unset( $data['title'], $data['slug'] );
		}
		self::note(
			$kind,
			$media ? 'media' : 'content',
			$media ? self::media_name( $after->ID ) : $after->post_title,
			array(
				'object_type' => $after->post_type,
				'object_id'   => $after->ID,
				'data'        => $data,
				'diff'        => $diff,
			)
		);
	}

	/**
	 * What a save of a post means, by its status before and after.
	 *
	 * @param string $from Status before.
	 * @param string $to   Status after.
	 * @return string
	 */
	private static function post_kind( $from, $to ) {
		if ( 'auto-draft' === $from || 'new' === $from ) {
			return 'post_created';
		}
		if ( 'trash' === $to && 'trash' !== $from ) {
			return 'post_trashed';
		}
		if ( 'trash' === $from && 'trash' !== $to ) {
			return 'post_restored';
		}
		if ( 'publish' === $to && 'publish' !== $from ) {
			return 'post_published';
		}
		if ( 'publish' === $from && 'publish' !== $to ) {
			return 'post_unpublished';
		}
		return 'post_updated';
	}

	/* ------------------------------------------------------------------ comparison */

	/**
	 * Splits a text into the pieces a comparison works with: lines, with markup and shortcodes
	 * as pieces of their own.
	 *
	 * @param string $text Text.
	 * @return string[]
	 */
	private static function pieces( $text ) {
		$text = str_replace( array( "\r\n", "\r" ), "\n", $text );
		$text = (string) preg_replace( '/(<[^<>]*>|\[[^\[\]]*\])/', "\n$1\n", $text );
		$out  = array();
		foreach ( explode( "\n", $text ) as $line ) {
			$line = trim( $line );
			if ( '' !== $line ) {
				$out[] = $line;
			}
		}
		return $out;
	}

	/**
	 * Builds the comparison of two texts: the changed pieces with two pieces of context each side,
	 * as JSON. It stays on the site; Lighthouse fetches it when somebody opens it.
	 *
	 * @param string $before Text before.
	 * @param string $after  Text after.
	 * @return string
	 */
	public static function compare( $before, $after ) {
		$from = self::pieces( $before );
		$to   = self::pieces( $after );
		if ( count( $from ) + count( $to ) > self::DIFF_LINES ) {
			return (string) wp_json_encode( array( 'too_large' => true ) );
		}
		if ( ! class_exists( 'Text_Diff', false ) ) {
			require_once ABSPATH . WPINC . '/wp-diff.php';
		}
		$diff  = new Text_Diff( 'auto', array( $from, $to ) );
		$parts = array();
		$size  = 0;
		$cut   = false;
		$add   = function ( $tag, array $lines ) use ( &$parts, &$size, &$cut ) {
			if ( $cut || ! $lines ) {
				return;
			}
			$lines = array_map(
				function ( $line ) {
					return mb_strlen( $line ) > LHC_Activity::LINE_MAX ? mb_substr( $line, 0, LHC_Activity::LINE_MAX ) . '…' : $line;
				},
				$lines
			);
			$size += strlen( implode( "\n", $lines ) );
			if ( $size > LHC_Activity::DIFF_MAX ) {
				$cut = true;
				return;
			}
			$parts[] = array( $tag, $lines );
		};
		$ops   = $diff->getDiff();
		$count = count( $ops );
		foreach ( $ops as $i => $op ) {
			if ( $op instanceof Text_Diff_Op_copy ) {
				$lines = (array) $op->orig;
				$head  = $i > 0 ? array_slice( $lines, 0, 2 ) : array();
				$tail  = $i < $count - 1 ? array_slice( $lines, -2 ) : array();
				if ( count( $lines ) <= count( $head ) + count( $tail ) + 1 ) {
					$add( '=', $lines );
					continue;
				}
				$add( '=', $head );
				if ( ! $cut ) {
					$parts[] = array( '…', count( $lines ) - count( $head ) - count( $tail ) );
				}
				$add( '=', $tail );
			} else {
				$add( '-', is_array( $op->orig ) ? $op->orig : array() );
				$add( '+', is_array( $op->final ) ? $op->final : array() );
			}
		}
		return (string) wp_json_encode(
			array(
				'parts' => $parts,
				'cut'   => $cut,
			)
		);
	}

	/* ------------------------------------------------------------------ terms and menus */

	/**
	 * Whether a taxonomy is one people edit as content.
	 *
	 * @param string $taxonomy Taxonomy.
	 * @return bool
	 */
	private static function content_taxonomy( $taxonomy ) {
		$object = get_taxonomy( $taxonomy );
		return $object && $object->show_ui && 'nav_menu' !== $taxonomy && 'wp_theme' !== $taxonomy && 'wp_template_part_area' !== $taxonomy;
	}

	/**
	 * Notes a change of a term.
	 *
	 * @param string $kind     What happened.
	 * @param string $name     Name of the term.
	 * @param int    $term_id  Term.
	 * @param string $taxonomy Taxonomy.
	 */
	private static function term( $kind, $name, $term_id, $taxonomy ) {
		if ( self::silent() || ! self::someone_signed_in() || ! self::content_taxonomy( $taxonomy ) ) {
			return;
		}
		$object = get_taxonomy( $taxonomy );
		self::note(
			$kind,
			'content',
			$name,
			array(
				'object_type' => $taxonomy,
				'object_id'   => $term_id,
				'data'        => array( 'type' => $object && isset( $object->labels->singular_name ) ? (string) $object->labels->singular_name : (string) $taxonomy ),
			)
		);
	}

	/**
	 * A term was created.
	 *
	 * @param int    $term_id  Term.
	 * @param int    $tt_id    Term taxonomy.
	 * @param string $taxonomy Taxonomy.
	 */
	public static function term_created( $term_id, $tt_id, $taxonomy ) {
		$term = get_term( $term_id, $taxonomy );
		self::term( 'term_created', $term && ! is_wp_error( $term ) ? $term->name : '', $term_id, $taxonomy );
	}

	/**
	 * A term was changed.
	 *
	 * @param int    $term_id  Term.
	 * @param int    $tt_id    Term taxonomy.
	 * @param string $taxonomy Taxonomy.
	 */
	public static function term_changed( $term_id, $tt_id, $taxonomy ) {
		$term = get_term( $term_id, $taxonomy );
		self::term( 'term_changed', $term && ! is_wp_error( $term ) ? $term->name : '', $term_id, $taxonomy );
	}

	/**
	 * A term or a menu is about to be deleted: its name is still readable.
	 *
	 * @param int    $term_id  Term.
	 * @param string $taxonomy Taxonomy.
	 */
	public static function term_leaving( $term_id, $taxonomy ) {
		$term = get_term( $term_id, $taxonomy );
		if ( $term && ! is_wp_error( $term ) ) {
			self::$leaving[ (int) $term_id ] = (string) $term->name;
		}
	}

	/**
	 * A term was deleted.
	 *
	 * @param int    $term_id  Term.
	 * @param int    $tt_id    Term taxonomy.
	 * @param string $taxonomy Taxonomy.
	 * @param mixed  $deleted  Term before.
	 */
	public static function term_deleted( $term_id, $tt_id, $taxonomy, $deleted = null ) {
		$name = $deleted instanceof WP_Term ? $deleted->name : ( isset( self::$leaving[ (int) $term_id ] ) ? self::$leaving[ (int) $term_id ] : '' );
		self::term( 'term_deleted', $name, $term_id, $taxonomy );
	}

	/**
	 * Name of a menu.
	 *
	 * @param int $menu_id Menu.
	 * @return string
	 */
	private static function menu_name( $menu_id ) {
		$menu = wp_get_nav_menu_object( $menu_id );
		return $menu ? (string) $menu->name : '#' . (int) $menu_id;
	}

	/**
	 * A menu was created.
	 *
	 * @param int $menu_id Menu.
	 */
	public static function menu_created( $menu_id ) {
		if ( self::silent() || ! self::someone_signed_in() ) {
			return;
		}
		self::$menus[ (int) $menu_id ] = false;
		self::note(
			'menu_created',
			'content',
			self::menu_name( $menu_id ),
			array(
				'object_type' => 'nav_menu',
				'object_id'   => $menu_id,
			)
		);
	}

	/**
	 * A menu was saved; its items as well, so it is noted once per request.
	 *
	 * @param int $menu_id Menu.
	 */
	public static function menu_saved( $menu_id ) {
		if ( self::silent() || ! self::someone_signed_in() || array_key_exists( (int) $menu_id, self::$menus ) ) {
			return;
		}
		self::$menus[ (int) $menu_id ] = self::menu_name( $menu_id );
		self::later();
	}

	/**
	 * A menu was deleted.
	 *
	 * @param int $menu_id Menu.
	 */
	public static function menu_deleted( $menu_id ) {
		if ( self::silent() || ! self::someone_signed_in() ) {
			return;
		}
		unset( self::$menus[ (int) $menu_id ] );
		self::note(
			'menu_deleted',
			'content',
			isset( self::$leaving[ (int) $menu_id ] ) ? self::$leaving[ (int) $menu_id ] : '#' . (int) $menu_id,
			array(
				'object_type' => 'nav_menu',
				'object_id'   => $menu_id,
			)
		);
	}

	/* ------------------------------------------------------------------ media */

	/**
	 * File name of a medium.
	 *
	 * @param int $attachment_id Medium.
	 * @return string
	 */
	private static function media_name( $attachment_id ) {
		$file = get_attached_file( $attachment_id, true );
		return $file ? wp_basename( (string) $file ) : (string) get_the_title( $attachment_id );
	}

	/**
	 * A medium was uploaded. The file itself stays where it is; type and size are noted.
	 *
	 * @param int $attachment_id Medium.
	 */
	public static function media_added( $attachment_id ) {
		if ( self::silent() || ! ( self::someone_signed_in() || ( defined( 'WP_CLI' ) && WP_CLI ) ) ) {
			return;
		}
		$file = get_attached_file( $attachment_id, true );
		$size = $file && is_file( $file ) ? (int) filesize( $file ) : 0;
		self::note(
			'media_added',
			'media',
			self::media_name( $attachment_id ),
			array(
				'object_type' => 'attachment',
				'object_id'   => $attachment_id,
				'data'        => array(
					'mime' => (string) get_post_mime_type( $attachment_id ),
					'size' => $size,
				),
			)
		);
	}

	/**
	 * Title, caption or description of a medium were changed.
	 *
	 * @param int     $attachment_id Medium.
	 * @param WP_Post $after         Medium after.
	 * @param WP_Post $before        Medium before.
	 */
	public static function media_changed( $attachment_id, $after, $before ) {
		if ( self::silent() || ! self::someone_signed_in() || ! $before instanceof WP_Post || ! $after instanceof WP_Post ) {
			return;
		}
		$id = (int) $attachment_id;
		if ( ! isset( self::$posts[ $id ] ) ) {
			self::$posts[ $id ] = array(
				'before' => $before,
				'meta'   => array(),
			);
		}
		self::$posts[ $id ]['after'] = $after;
		self::later();
	}

	/**
	 * A medium is about to be deleted.
	 *
	 * @param int $attachment_id Medium.
	 */
	public static function media_deleted( $attachment_id ) {
		if ( self::silent() || ! ( self::someone_signed_in() || ( defined( 'WP_CLI' ) && WP_CLI ) ) ) {
			return;
		}
		unset( self::$posts[ (int) $attachment_id ] );
		self::note(
			'media_deleted',
			'media',
			self::media_name( $attachment_id ),
			array(
				'object_type' => 'attachment',
				'object_id'   => $attachment_id,
				'data'        => array( 'mime' => (string) get_post_mime_type( $attachment_id ) ),
			)
		);
	}

	/* ------------------------------------------------------------------ comments */

	/**
	 * Whether a change of a comment is moderation by a person: comments written by visitors and
	 * their texts and names are not noted.
	 *
	 * @param WP_Comment|null $comment Comment.
	 * @return bool
	 */
	private static function moderated( $comment ) {
		return $comment instanceof WP_Comment && ! self::silent() && self::may( 'moderate_comments' );
	}

	/**
	 * Notes moderation of a comment.
	 *
	 * @param string     $kind    What happened.
	 * @param WP_Comment $comment Comment.
	 * @param array      $data    Details.
	 */
	private static function comment( $kind, $comment, array $data = array() ) {
		$post = get_post( (int) $comment->comment_post_ID );
		self::note(
			$kind,
			'comments',
			$post ? $post->post_title : '',
			array(
				'object_type' => 'comment',
				'object_id'   => $comment->comment_ID,
				'data'        => $data,
			)
		);
	}

	/**
	 * The status of a comment changed.
	 *
	 * @param string     $new_status New status.
	 * @param string     $old_status Old status.
	 * @param WP_Comment $comment    Comment.
	 */
	public static function comment_status( $new_status, $old_status, $comment ) {
		if ( $new_status !== $old_status && self::moderated( $comment ) ) {
			self::comment(
				'comment_status',
				$comment,
				array(
					'from' => (string) $old_status,
					'to'   => (string) $new_status,
				)
			);
		}
	}

	/**
	 * A comment was edited.
	 *
	 * @param int $comment_id Comment.
	 */
	public static function comment_edited( $comment_id ) {
		$comment = get_comment( $comment_id );
		if ( self::moderated( $comment ) ) {
			self::comment( 'comment_edited', $comment );
		}
	}

	/**
	 * A comment is deleted for good.
	 *
	 * @param int        $comment_id Comment.
	 * @param WP_Comment $comment    Comment.
	 */
	public static function comment_deleted( $comment_id, $comment = null ) {
		$comment = $comment instanceof WP_Comment ? $comment : get_comment( $comment_id );
		if ( self::moderated( $comment ) ) {
			self::comment( 'comment_deleted', $comment );
		}
	}

	/* ------------------------------------------------------------------ settings */

	/**
	 * Settings of WordPress whose values are noted; of all other settings only the name is.
	 *
	 * @return string[]
	 */
	public static function core_options() {
		return array( 'blogname', 'blogdescription', 'siteurl', 'home', 'admin_email', 'new_admin_email', 'users_can_register', 'default_role', 'blog_public', 'permalink_structure', 'category_base', 'tag_base', 'show_on_front', 'page_on_front', 'page_for_posts', 'posts_per_page', 'posts_per_rss', 'rss_use_excerpt', 'default_comment_status', 'default_ping_status', 'comment_registration', 'comment_moderation', 'comment_previously_approved', 'require_name_email', 'close_comments_for_old_posts', 'thread_comments', 'show_avatars', 'avatar_default', 'WPLANG', 'timezone_string', 'gmt_offset', 'date_format', 'time_format', 'start_of_week', 'default_category', 'default_post_format', 'uploads_use_yearmonth_folders', 'wp_page_for_privacy_policy', 'template', 'stylesheet', 'site_icon', 'moderation_keys', 'disallowed_keys', 'comment_max_links' );
	}

	/**
	 * Whether a setting is written by WordPress or plugins on their own rather than by a person.
	 *
	 * @param string $option Name.
	 * @return bool
	 */
	private static function automatic_option( $option ) {
		if ( 0 === strpos( $option, 'lhc_' ) || 0 === strpos( $option, '_transient' ) || 0 === strpos( $option, '_site_transient' ) ) {
			return true;
		}
		if ( in_array( $option, array( 'cron', 'rewrite_rules', 'active_plugins', 'uninstall_plugins', 'recently_activated', 'recently_edited', 'db_upgraded', 'can_compress_scripts', 'auto_core_update_notified', 'auto_updater.lock', 'core_updater.lock', 'finished_splitting_shared_terms', 'fresh_site', 'theme_switched', 'auto_plugin_theme_update_emails', 'recovery_keys', 'recovery_mode_email_last_sent', 'user_count', 'wp_force_deactivated_plugins', 'https_detection_errors', 'admin_email_lifespan', 'nav_menu_options' ), true ) ) {
			return true;
		}
		$result = (bool) preg_match( '/(_lock|_cache|cache_|_version|_db_version|dismiss|notice|_last_|_timestamp|_stats|_count$|_counter|_queue|_session|_nonce|_flush|rewrite|_hash$|_checked$|_log$)/i', $option );
		/**
		 * Whether the activity log leaves a changed setting out.
		 *
		 * @param bool   $result Leave it out.
		 * @param string $option Name of the setting.
		 */
		return (bool) apply_filters( 'lighthouse_activity_ignore_option', $result, $option );
	}

	/**
	 * Whether a changed setting was changed by a person who manages the site.
	 *
	 * @param string $option Name.
	 * @return bool
	 */
	private static function settable( $option ) {
		if ( self::$quiet > 0 || self::silent() || self::automatic_option( (string) $option ) ) {
			return false;
		}
		if ( ( defined( 'WP_INSTALLING' ) && WP_INSTALLING ) || ( function_exists( 'wp_doing_cron' ) && wp_doing_cron() ) ) {
			return false;
		}
		if ( defined( 'WP_CLI' ) && WP_CLI ) {
			return true;
		}
		$method = isset( $_SERVER['REQUEST_METHOD'] ) ? strtoupper( sanitize_key( wp_unslash( $_SERVER['REQUEST_METHOD'] ) ) ) : 'GET';
		if ( 'GET' === $method || ! self::someone_signed_in() || ! self::may( 'manage_options' ) ) {
			return false;
		}
		// phpcs:ignore WordPress.Security.NonceVerification.Missing -- only reads which action runs.
		$action = isset( $_POST['action'] ) ? sanitize_key( wp_unslash( $_POST['action'] ) ) : '';
		if ( wp_doing_ajax() && in_array( $action, array( 'heartbeat', 'wp-remove-post-lock', 'closed-postboxes', 'meta-box-order', 'dismiss-wp-pointer', 'update-welcome-panel', 'wp-compression-test', 'health-check-site-status-result' ), true ) ) {
			return false;
		}
		return is_admin() || ( defined( 'REST_REQUEST' ) && REST_REQUEST );
	}

	/**
	 * Remembers a changed setting for the entry at the end of the request.
	 *
	 * @param string $option    Name.
	 * @param mixed  $old_value Value before.
	 * @param mixed  $new_value Value after.
	 */
	private static function remember_option( $option, $old_value, $new_value ) {
		if ( ! isset( self::$options[ $option ] ) ) {
			self::$options[ $option ] = array( 'from' => $old_value );
		}
		self::$options[ $option ]['to'] = $new_value;
		self::later();
	}

	/**
	 * A setting was changed.
	 *
	 * @param string $option    Name.
	 * @param mixed  $old_value Value before.
	 * @param mixed  $new_value Value after.
	 */
	public static function option_changed( $option, $old_value, $new_value ) {
		if ( self::settable( $option ) ) {
			self::remember_option( (string) $option, $old_value, $new_value );
		}
	}

	/**
	 * A setting was added.
	 *
	 * @param string $option Name.
	 * @param mixed  $value  Value.
	 */
	public static function option_added( $option, $value ) {
		if ( self::settable( $option ) ) {
			self::remember_option( (string) $option, null, $value );
		}
	}

	/**
	 * A setting was deleted.
	 *
	 * @param string $option Name.
	 */
	public static function option_deleted( $option ) {
		if ( self::settable( $option ) ) {
			self::remember_option( (string) $option, '…', null );
		}
	}

	/**
	 * A value of a setting as text.
	 *
	 * @param mixed $value Value.
	 * @return string
	 */
	private static function option_text( $value ) {
		if ( null === $value ) {
			return '';
		}
		if ( is_bool( $value ) ) {
			return $value ? '1' : '0';
		}
		return is_scalar( $value ) ? (string) $value : (string) wp_json_encode( $value );
	}

	/**
	 * Where the settings of the request were changed: page of settings, plugin page, Customizer,
	 * REST API or command line.
	 *
	 * @return string
	 */
	private static function settings_source() {
		// phpcs:disable WordPress.Security.NonceVerification -- only reads where the change was made.
		if ( defined( 'WP_CLI' ) && WP_CLI ) {
			return 'cli';
		}
		if ( isset( $_POST['option_page'] ) ) {
			return 'options-' . sanitize_key( wp_unslash( $_POST['option_page'] ) );
		}
		if ( isset( $_POST['wp_customize'] ) ) {
			return 'customizer';
		}
		if ( isset( $_GET['page'] ) ) {
			return 'page-' . sanitize_key( wp_unslash( $_GET['page'] ) );
		}
		if ( defined( 'REST_REQUEST' ) && REST_REQUEST ) {
			return 'rest';
		}
		if ( wp_doing_ajax() && isset( $_POST['action'] ) ) {
			return 'ajax-' . sanitize_key( wp_unslash( $_POST['action'] ) );
		}
		// phpcs:enable
		return isset( $GLOBALS['pagenow'] ) ? sanitize_file_name( (string) $GLOBALS['pagenow'] ) : '';
	}

	/**
	 * Notes the settings changed during the request in one entry: values of WordPress settings,
	 * names of the others.
	 *
	 * @param array $options Changed settings.
	 */
	private static function note_settings( array $options ) {
		$core   = self::core_options();
		$values = array();
		$others = array();
		foreach ( $options as $name => $change ) {
			$from = self::option_text( $change['from'] );
			$to   = self::option_text( $change['to'] );
			if ( $from === $to ) {
				continue;
			}
			if ( in_array( $name, $core, true ) ) {
				$values[ $name ] = array(
					'from' => $from,
					'to'   => $to,
				);
			} elseif ( 0 === strpos( $name, 'theme_mods_' ) ) {
				$others[] = 'theme_mods';
			} elseif ( 0 === strpos( $name, 'widget_' ) || 'sidebars_widgets' === $name ) {
				$others[] = 'widgets';
			} else {
				$others[] = $name;
			}
		}
		$others = array_values( array_unique( $others ) );
		if ( ! $values && ! $others ) {
			return;
		}
		$source = self::settings_source();
		self::note(
			'customizer' === $source ? 'customizer_saved' : 'settings_changed',
			'settings',
			$source,
			array(
				'object_type' => 'option',
				'data'        => array(
					'values' => $values,
					'names'  => array_slice( $others, 0, 30 ),
					'more'   => max( 0, count( $others ) - 30 ),
				),
			)
		);
	}

	/**
	 * The Customizer saved; what it changed comes with the settings of the request.
	 */
	public static function customizer_saved() {
		if ( ! self::silent() && ! self::$options ) {
			self::note( 'customizer_saved', 'settings', 'customizer', array( 'object_type' => 'option' ) );
		}
	}

	/**
	 * Settings written while a plugin is activated, deactivated or updated belong to that change.
	 */
	public static function hush() {
		++self::$quiet;
	}

	/**
	 * The change of a plugin is over.
	 */
	public static function unhush() {
		self::$quiet = max( 0, self::$quiet - 1 );
	}

	/**
	 * Settings written while a package is installed belong to the installation.
	 *
	 * @param mixed $response Answer of the filter, passed on.
	 * @return mixed
	 */
	public static function hush_filter( $response ) {
		self::hush();
		return $response;
	}

	/* ------------------------------------------------------------------ file editor and tools */

	/**
	 * The file editor of WordPress is about to save a file: its fingerprint is kept to see at the
	 * end of the request whether it changed.
	 */
	public static function file_editing() {
		// phpcs:disable WordPress.Security.NonceVerification.Missing -- WordPress checks the request itself; this only reads which file it is.
		if ( self::silent() || empty( $_POST['file'] ) ) {
			return;
		}
		$file = wp_unslash( (string) $_POST['file'] ); // phpcs:ignore WordPress.Security.ValidatedSanitizedInput.InputNotSanitized -- checked with validate_file below.
		if ( 0 !== validate_file( $file ) ) {
			return;
		}
		if ( ! empty( $_POST['plugin'] ) ) {
			$owner = sanitize_text_field( wp_unslash( (string) $_POST['plugin'] ) );
			$path  = WP_PLUGIN_DIR . '/' . $file;
			$kind  = 'plugin';
		} elseif ( ! empty( $_POST['theme'] ) ) {
			$owner = sanitize_file_name( wp_unslash( (string) $_POST['theme'] ) );
			$theme = wp_get_theme( $owner );
			$path  = $theme->exists() ? $theme->get_stylesheet_directory() . '/' . $file : '';
			$kind  = 'theme';
		} else {
			return;
		}
		// phpcs:enable
		if ( '' === $path || ! is_file( $path ) ) {
			return;
		}
		self::$edited = array(
			'path'  => $path,
			'file'  => $file,
			'owner' => $owner,
			'kind'  => $kind,
			'hash'  => (string) md5_file( $path ),
		);
		self::later();
	}

	/**
	 * The content of the site was exported.
	 *
	 * @param array $args What was exported.
	 */
	public static function exported( $args ) {
		self::note( 'export', 'tools', is_array( $args ) && isset( $args['content'] ) ? (string) $args['content'] : 'all', array( 'object_type' => 'export' ) );
	}

	/**
	 * An import started.
	 */
	public static function imported() {
		self::note( 'import', 'tools', '', array( 'object_type' => 'import' ) );
	}

	/**
	 * The personal data of a request were exported.
	 *
	 * @param string $archive    Path of the archive.
	 * @param string $url        Address of the archive.
	 * @param string $report     Path of the report.
	 * @param int    $request_id Request.
	 */
	public static function privacy_exported( $archive, $url, $report, $request_id ) {
		self::note(
			'privacy_export',
			'tools',
			'#' . (int) $request_id,
			array(
				'object_type' => 'user_request',
				'object_id'   => $request_id,
			)
		);
	}

	/**
	 * The personal data of a request were erased.
	 *
	 * @param int $request_id Request.
	 */
	public static function privacy_erased( $request_id ) {
		self::note(
			'privacy_erased',
			'tools',
			'#' . (int) $request_id,
			array(
				'object_type' => 'user_request',
				'object_id'   => $request_id,
			)
		);
	}

	/* ------------------------------------------------------------------ changes noted elsewhere */

	/**
	 * Takes over a change of plugins, themes or WordPress that the connector notes for its
	 * notifications.
	 *
	 * @param string $kind    What happened.
	 * @param string $name    Name.
	 * @param string $version Version.
	 */
	public static function from_event( $kind, $name, $version ) {
		if ( 0 === strpos( $kind, 'plugin_' ) || 0 === strpos( $kind, 'theme_' ) ) {
			$cat = 'extensions';
		} elseif ( 'core_updated' === $kind ) {
			$cat = 'core';
		} else {
			return;
		}
		self::note(
			$kind,
			$cat,
			$name,
			array(
				'object_type' => 0 === strpos( $kind, 'theme_' ) ? 'theme' : ( 'core' === $cat ? 'core' : 'plugin' ),
				'data'        => '' !== (string) $version ? array( 'version' => (string) $version ) : array(),
			)
		);
	}

	/* ------------------------------------------------------------------ for Lighthouse */

	/**
	 * Where the log of the site stands, for the report.
	 *
	 * @return array|null
	 */
	public static function report() {
		if ( ! LHC_State::has_cap( 'activity' ) || (int) get_option( self::OPTION_DB, 0 ) !== self::DB_VERSION ) {
			return LHC_State::has_cap( 'activity' ) ? array(
				'head'   => 0,
				'oldest' => 0,
				'days'   => self::days(),
			) : null;
		}
		global $wpdb;
		$table = self::table();
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
		$row = $wpdb->get_row( "SELECT MAX(id) AS head, MIN(id) AS oldest FROM {$table}", ARRAY_A );
		return array(
			'head'   => (int) ( $row ? $row['head'] : 0 ),
			'oldest' => (int) ( $row ? $row['oldest'] : 0 ),
			'days'   => self::days(),
		);
	}

	/**
	 * The entries after one Lighthouse already has, oldest first.
	 *
	 * @param array $args after, limit.
	 * @return array
	 */
	public static function read( array $args ) {
		$after = isset( $args['after'] ) ? max( 0, (int) $args['after'] ) : 0;
		$limit = isset( $args['limit'] ) ? max( 1, min( self::READ_MAX, (int) $args['limit'] ) ) : self::READ_MAX;
		$state = self::report();
		$items = array();
		if ( $state && $state['head'] > $after ) {
			global $wpdb;
			$table = self::table();
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
			$rows = $wpdb->get_results( $wpdb->prepare( "SELECT id, t, kind, cat, actor, via, object_type, object_id, object, data, diff IS NOT NULL AS has_diff FROM {$table} WHERE id > %d ORDER BY id ASC LIMIT %d", $after, $limit ), ARRAY_A );
			foreach ( (array) $rows as $row ) {
				$data    = json_decode( (string) $row['data'], true );
				$items[] = array(
					'id'          => (int) $row['id'],
					't'           => (int) $row['t'],
					'kind'        => (string) $row['kind'],
					'cat'         => (string) $row['cat'],
					'actor'       => (string) $row['actor'],
					'via'         => (string) $row['via'],
					'object_type' => (string) $row['object_type'],
					'object_id'   => (int) $row['object_id'],
					'object'      => (string) $row['object'],
					'data'        => is_array( $data ) ? $data : array(),
					'diff'        => (bool) $row['has_diff'],
				);
			}
		}
		return array(
			'quiet'  => true,
			'head'   => $state ? (int) $state['head'] : 0,
			'oldest' => $state ? (int) $state['oldest'] : 0,
			'items'  => $items,
		);
	}

	/**
	 * The comparison of an entry. It shows content of the site, so the connection needs the
	 * capability "content" as well.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	public static function diff( array $args ) {
		if ( ! LHC_State::has_cap( 'content' ) ) {
			return new WP_Error( 'lhc_not_allowed', __( 'This site does not allow the action.', 'lighthouse-connector' ) );
		}
		$id = isset( $args['id'] ) ? absint( $args['id'] ) : 0;
		if ( ! $id || (int) get_option( self::OPTION_DB, 0 ) !== self::DB_VERSION ) {
			return new WP_Error( 'lhc_not_found', __( 'The entry is no longer on the site.', 'lighthouse-connector' ) );
		}
		global $wpdb;
		$table = self::table();
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
		$diff = $wpdb->get_var( $wpdb->prepare( "SELECT diff FROM {$table} WHERE id = %d", $id ) );
		if ( null === $diff ) {
			return new WP_Error( 'lhc_not_found', __( 'The entry is no longer on the site.', 'lighthouse-connector' ) );
		}
		$parsed = json_decode( (string) $diff, true );
		return array(
			'quiet' => true,
			'diff'  => is_array( $parsed ) ? $parsed : array(),
		);
	}
}
