<?php
/**
 * Technical user for backend access through Lighthouse.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * WordPress ties every session to a user. The connector therefore keeps one clearly
 * named administrator account that can only sign in with a one-time token issued
 * for Lighthouse. Password sign-in, application passwords and password resets are
 * blocked for it, and other users cannot edit or delete it.
 */
class LHC_Tech_User {

	const LOGIN    = 'lighthouse-service';
	const META_KEY = 'lhc_tech_user';

	/**
	 * Registers the protections.
	 */
	public static function init() {
		add_action( 'admin_init', array( __CLASS__, 'end_old_sessions' ) );
		add_filter( 'authenticate', array( __CLASS__, 'block_password_login' ), 100, 1 );
		add_filter( 'determine_current_user', array( __CLASS__, 'block_sessions' ), 100 );
		add_filter( 'wp_is_application_passwords_available_for_user', array( __CLASS__, 'block_app_passwords' ), 10, 2 );
		add_filter( 'allow_password_reset', array( __CLASS__, 'block_password_reset' ), 10, 2 );
		add_filter( 'map_meta_cap', array( __CLASS__, 'protect_account' ), 10, 4 );
		add_filter( 'auth_cookie_expiration', array( __CLASS__, 'session_length' ), 10, 2 );
		add_action( 'pre_get_users', array( __CLASS__, 'hide_from_lists' ) );
	}

	/**
	 * ID of the technical user, or 0 when it does not exist.
	 *
	 * @return int
	 */
	public static function id() {
		$id = (int) LHC_State::value( 'tech_user_id', 0 );
		if ( $id && get_userdata( $id ) && get_user_meta( $id, self::META_KEY, true ) ) {
			return $id;
		}
		return 0;
	}

	/**
	 * Whether the given user is the technical user.
	 *
	 * @param int $user_id User ID.
	 * @return bool
	 */
	public static function is( $user_id ) {
		return in_array( (int) $user_id, self::ids(), true );
	}

	/**
	 * Technical users of all connections. Every connection has its own, so sessions and
	 * authorship stay apart.
	 *
	 * @return int[]
	 */
	public static function ids() {
		$out = array();
		foreach ( LHC_State::slots() as $slot ) {
			$id = (int) LHC_State::in_slot( $slot, array( __CLASS__, 'id' ) );
			if ( $id ) {
				$out[] = $id;
			}
		}
		return $out;
	}

	/**
	 * Display name of the technical user of the connection in use.
	 *
	 * @return string
	 */
	private static function label() {
		$name = (string) LHC_State::value( 'instance_name' );
		return ( LHC_State::is_primary() || '' === $name ) ? __( 'Lighthouse management', 'lighthouse-connector' ) : mb_substr( sprintf( __( 'Lighthouse management (%s)', 'lighthouse-connector' ), $name ), 0, 60 );
	}

	/**
	 * Creates the technical user if it does not exist yet.
	 *
	 * @return int|WP_Error User ID.
	 */
	public static function ensure() {
		$id = self::id();
		if ( $id ) {
			return $id;
		}
		$login  = self::LOGIN;
		$suffix = 1;
		while ( username_exists( $login ) ) {
			++$suffix;
			$login = self::LOGIN . '-' . $suffix;
		}
		$id = wp_insert_user(
			array(
				'user_login'   => $login,
				'user_pass'    => wp_generate_password( 64, true, true ),
				'display_name' => self::label(),
				'nickname'     => self::label(),
				'description'  => __( 'Technical user of the WP Lighthouse Connector. Sign-in only through Lighthouse.', 'lighthouse-connector' ),
				'role'         => 'administrator',
			)
		);
		if ( is_wp_error( $id ) ) {
			return $id;
		}
		update_user_meta( $id, self::META_KEY, 1 );
		LHC_State::update( array( 'tech_user_id' => (int) $id ) );
		return (int) $id;
	}

	/**
	 * Ends all sessions of the technical user.
	 */
	public static function destroy_sessions() {
		$id = self::id();
		if ( $id && class_exists( 'WP_Session_Tokens' ) ) {
			WP_Session_Tokens::get_instance( $id )->destroy_all();
		}
	}

	/**
	 * Deletes the technical user and hands its content to another user.
	 *
	 * @param int $reassign_to User who receives the content, 0 to pick an administrator.
	 */
	public static function delete( $reassign_to = 0 ) {
		$id = self::id();
		if ( ! $id ) {
			return;
		}
		require_once ABSPATH . 'wp-admin/includes/user.php';
		if ( ! $reassign_to || ! get_userdata( $reassign_to ) || (int) $reassign_to === $id ) {
			$admins      = get_users(
				array(
					'role'    => 'administrator',
					'exclude' => array( $id ),
					'number'  => 1,
					'fields'  => 'ID',
					'orderby' => 'ID',
				)
			);
			$reassign_to = $admins ? (int) $admins[0] : null;
		}
		// The protection below would otherwise stop the deletion.
		remove_filter( 'map_meta_cap', array( __CLASS__, 'protect_account' ), 10 );
		wp_delete_user( $id, $reassign_to );
		LHC_State::update( array( 'tech_user_id' => 0 ) );
	}

	/**
	 * Rejects every password based sign-in of the technical user.
	 *
	 * @param WP_User|WP_Error|null $user Result so far.
	 * @return WP_User|WP_Error|null
	 */
	public static function block_password_login( $user ) {
		if ( $user instanceof WP_User && self::is( $user->ID ) ) {
			return new WP_Error( 'invalid_username', __( 'Invalid sign-in details.', 'lighthouse-connector' ) );
		}
		return $user;
	}

	/**
	 * A technical user has a session in the browser only where its connection allows signing in
	 * as the Lighthouse user; otherwise it works only inside the commands of its connection, which
	 * sign it in for that command alone, and a cookie of it counts as none.
	 *
	 * @param int|false $user_id User found so far.
	 * @return int|false
	 */
	public static function block_sessions( $user_id ) {
		if ( $user_id && self::is( (int) $user_id ) && ! self::may_sign_in( (int) $user_id ) ) {
			return 0;
		}
		return $user_id;
	}

	/**
	 * Whether the connection a technical user belongs to allows a browser session of it.
	 *
	 * @param int $user_id User ID.
	 * @return bool
	 */
	public static function may_sign_in( $user_id ) {
		foreach ( LHC_State::paired_slots( true ) as $slot ) {
			$allowed = LHC_State::in_slot(
				$slot,
				function () use ( $user_id ) {
					return self::id() === (int) $user_id && LHC_State::has_cap( 'login' ) && LHC_State::has_cap( 'login_tech' );
				}
			);
			if ( $allowed ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Ends the browser sessions of all technical users; sessions from versions that still signed
	 * them in end with the update.
	 */
	public static function end_old_sessions() {
		if ( get_option( 'lhc_tech_sessions_ended' ) === LHC_VERSION ) {
			return;
		}
		foreach ( LHC_State::slots() as $slot ) {
			LHC_State::in_slot( $slot, array( __CLASS__, 'destroy_sessions' ) );
		}
		update_option( 'lhc_tech_sessions_ended', LHC_VERSION, false );
	}

	/**
	 * Disables application passwords for the technical user.
	 *
	 * @param bool    $available Whether application passwords are available.
	 * @param WP_User $user      User.
	 * @return bool
	 */
	public static function block_app_passwords( $available, $user ) {
		return ( $user instanceof WP_User && self::is( $user->ID ) ) ? false : $available;
	}

	/**
	 * Disables password resets for the technical user.
	 *
	 * @param bool $allow   Whether a reset is allowed.
	 * @param int  $user_id User ID.
	 * @return bool
	 */
	public static function block_password_reset( $allow, $user_id ) {
		return self::is( $user_id ) ? false : $allow;
	}

	/**
	 * Prevents editing, deleting and role changes of the technical user.
	 *
	 * @param string[] $caps    Required primitive capabilities.
	 * @param string   $cap     Requested capability.
	 * @param int      $user_id Acting user.
	 * @param array    $args    Arguments, the first one is the target user.
	 * @return string[]
	 */
	public static function protect_account( $caps, $cap, $user_id, $args ) {
		if ( in_array( $cap, array( 'edit_user', 'delete_user', 'remove_user', 'promote_user' ), true ) && ! empty( $args[0] ) && self::is( $args[0] ) ) {
			return array( 'do_not_allow' );
		}
		return $caps;
	}

	/**
	 * Keeps sessions of the technical user short.
	 *
	 * @param int $length  Lifetime in seconds.
	 * @param int $user_id User ID.
	 * @return int
	 */
	public static function session_length( $length, $user_id ) {
		return self::is( $user_id ) ? 8 * HOUR_IN_SECONDS : $length;
	}

	/**
	 * Whether the technical user is hidden from user lists on this site.
	 *
	 * @return bool
	 */
	public static function is_hidden() {
		return (bool) LHC_State::value( 'hide_tech_user', false );
	}

	/**
	 * Leaves the technical user out of user lists when hiding is enabled for this site.
	 * The connector settings page always states that the account exists.
	 *
	 * @param WP_User_Query $query Query.
	 */
	public static function hide_from_lists( $query ) {
		$hidden = array();
		foreach ( LHC_State::slots() as $slot ) {
			$state = LHC_State::state_of( $slot );
			if ( ! empty( $state['hide_tech_user'] ) && ! empty( $state['tech_user_id'] ) ) {
				$hidden[] = (int) $state['tech_user_id'];
			}
		}
		if ( ! $hidden ) {
			return;
		}
		$exclude = array_merge( (array) $query->get( 'exclude' ), $hidden );
		$query->set( 'exclude', array_unique( array_map( 'intval', $exclude ) ) );
	}
}
