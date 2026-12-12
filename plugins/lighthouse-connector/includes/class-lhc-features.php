<?php
/**
 * Functions of WordPress a site does not need, and the e-mails WordPress sends on its own.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Switches that turn off parts of WordPress small plugins are otherwise installed for: comments,
 * the search, the REST API for visitors, Site Health, the update notices of the backend, and the
 * notification e-mails of WordPress itself. Everything is on as WordPress delivers it until a
 * switch says otherwise; mail of other plugins is touched only by the switch that stops every
 * e-mail, which is meant for test copies of a site.
 */
class LHC_Features {

	const OPTION = 'lhc_features';

	/**
	 * The switches that close a function of the site to visitors; they belong to its security.
	 */
	const EXPOSED = array( 'comments', 'search', 'rest_guests' );

	/**
	 * The switches that turn a function of the backend off.
	 */
	const FUNCTIONS = array( 'site_health', 'update_notices' );

	/**
	 * The switches that stop a kind of e-mail of WordPress.
	 */
	const MAILS = array( 'mail_updates', 'mail_new_user', 'mail_password_reset', 'mail_comments', 'mail_all' );

	/**
	 * What happens to the e-mails that are stopped.
	 */
	const REPORT = array( 'mail_report' );

	/**
	 * Whether the next e-mail WordPress sends was reported and is not sent.
	 *
	 * @var bool
	 */
	private static $swallow = false;

	/**
	 * All switches.
	 *
	 * @return string[]
	 */
	public static function keys() {
		return array_merge( self::EXPOSED, self::FUNCTIONS, self::MAILS, self::REPORT );
	}

	/**
	 * The switches with their labels and notes.
	 *
	 * @return array<string,array{label:string,help:string}>
	 */
	public static function switches() {
		return array(
			'comments'            => array(
				'label' => __( 'Switch off comments', 'lighthouse-connector' ),
				'help'  => __( 'No new comments or pingbacks, existing ones are hidden, the comment area leaves the backend.', 'lighthouse-connector' ),
			),
			'search'              => array(
				'label' => __( 'Switch off the search of the site', 'lighthouse-connector' ),
				'help'  => __( 'Search requests of visitors end on the “not found” page; search forms are not shown.', 'lighthouse-connector' ),
			),
			'rest_guests'         => array(
				'label' => __( 'REST API only for signed-in users', 'lighthouse-connector' ),
				'help'  => __( 'Do not switch on if forms or other functions of the site use the REST API for visitors.', 'lighthouse-connector' ),
			),
			'site_health'         => array(
				'label' => __( 'Hide Site Health', 'lighthouse-connector' ),
				'help'  => '',
			),
			'update_notices'      => array(
				'label' => __( 'Hide update notices in the backend', 'lighthouse-connector' ),
				'help'  => __( 'The page “Updates” stays reachable.', 'lighthouse-connector' ),
			),
			'mail_updates'        => array(
				'label' => __( 'No e-mails about automatic updates', 'lighthouse-connector' ),
				'help'  => '',
			),
			'mail_new_user'       => array(
				'label' => __( 'No e-mail to the administrator about new users', 'lighthouse-connector' ),
				'help'  => __( 'The new user still receives the e-mail for setting the password.', 'lighthouse-connector' ),
			),
			'mail_password_reset' => array(
				'label' => __( 'No e-mail to the administrator about reset passwords', 'lighthouse-connector' ),
				'help'  => '',
			),
			'mail_comments'       => array(
				'label' => __( 'No e-mails about new comments', 'lighthouse-connector' ),
				'help'  => '',
			),
			'mail_all'            => array(
				'label' => __( 'Send no e-mails at all', 'lighthouse-connector' ),
				'help'  => __( 'Also no e-mails of plugins, for a test copy of a site. Plugins that send without WordPress are not covered.', 'lighthouse-connector' ),
			),
			'mail_report'         => array(
				'label' => __( 'Report stopped e-mails to Lighthouse', 'lighthouse-connector' ),
				'help'  => __( 'Subject and text of the e-mails stopped above appear as notifications in Lighthouse.', 'lighthouse-connector' ),
			),
		);
	}

	/**
	 * Switches that are turned on.
	 *
	 * @return string[]
	 */
	public static function enabled() {
		$stored = get_option( self::OPTION, array() );
		return is_array( $stored ) ? array_values( array_intersect( self::keys(), $stored ) ) : array();
	}

	/**
	 * Whether a switch is turned on.
	 *
	 * @param string $key Switch.
	 * @return bool
	 */
	public static function is_on( $key ) {
		return in_array( $key, self::enabled(), true );
	}

	/**
	 * Turns switches on or off. Switches that are not named keep their state.
	 *
	 * @param array<string,bool> $changes Switch => state.
	 */
	public static function set( array $changes ) {
		$enabled = array_fill_keys( self::enabled(), true );
		foreach ( $changes as $key => $on ) {
			if ( ! in_array( $key, self::keys(), true ) ) {
				continue;
			}
			if ( $on ) {
				$enabled[ $key ] = true;
			} else {
				unset( $enabled[ $key ] );
			}
		}
		update_option( self::OPTION, array_keys( $enabled ), true );
	}

	/**
	 * Applies the switches that are turned on.
	 */
	public static function init() {
		$on = self::enabled();
		if ( ! $on ) {
			return;
		}
		if ( in_array( 'comments', $on, true ) ) {
			self::comments_off();
		}
		if ( in_array( 'search', $on, true ) ) {
			add_action( 'parse_query', array( __CLASS__, 'refuse_search' ) );
			add_filter( 'get_search_form', '__return_empty_string', 99 );
			add_filter( 'render_block_core/search', '__return_empty_string', 99 );
			add_action( 'widgets_init', array( __CLASS__, 'drop_search_widget' ), 99 );
		}
		if ( in_array( 'rest_guests', $on, true ) ) {
			add_filter( 'rest_authentication_errors', array( __CLASS__, 'guard_rest' ), 99 );
		}
		if ( in_array( 'site_health', $on, true ) ) {
			add_action( 'admin_menu', array( __CLASS__, 'hide_site_health' ), 99 );
			add_action( 'wp_dashboard_setup', array( __CLASS__, 'drop_site_health_widget' ), 99 );
			add_action( 'admin_init', array( __CLASS__, 'leave_site_health' ) );
		}
		if ( in_array( 'update_notices', $on, true ) ) {
			add_action( 'admin_init', array( __CLASS__, 'drop_update_nags' ) );
			add_filter( 'wp_get_update_data', array( __CLASS__, 'no_update_counts' ), 99 );
			add_filter( 'update_footer', '__return_empty_string', 99 );
		}
		$report = in_array( 'mail_report', $on, true );
		if ( in_array( 'mail_updates', $on, true ) ) {
			if ( $report ) {
				// WordPress writes the e-mail; it is reported and then not sent.
				foreach ( array( 'auto_core_update_email', 'auto_plugin_theme_update_email', 'automatic_updates_debug_email' ) as $filter ) {
					add_filter( $filter, array( __CLASS__, 'report_update_mail' ), 99 );
				}
				add_filter( 'send_core_update_notification_email', '__return_false', 99 );
			} else {
				foreach ( array( 'auto_core_update_send_email', 'auto_plugin_update_send_email', 'auto_theme_update_send_email', 'send_core_update_notification_email', 'automatic_updates_send_debug_email' ) as $filter ) {
					add_filter( $filter, '__return_false', 99 );
				}
			}
		}
		if ( in_array( 'mail_new_user', $on, true ) ) {
			if ( $report ) {
				add_filter( 'wp_new_user_notification_email_admin', array( __CLASS__, 'report_user_mail' ), 99 );
			} else {
				add_filter( 'wp_send_new_user_notification_to_admin', '__return_false', 99 );
			}
		}
		if ( in_array( 'mail_password_reset', $on, true ) ) {
			if ( $report ) {
				add_filter( 'wp_password_change_notification_email', array( __CLASS__, 'report_password_mail' ), 99 );
			} else {
				add_action( 'init', array( __CLASS__, 'drop_password_notice' ) );
			}
		}
		if ( in_array( 'mail_comments', $on, true ) ) {
			add_filter( 'notify_post_author', $report ? array( __CLASS__, 'report_comment' ) : '__return_false', 99, 2 );
			add_filter( 'notify_moderator', $report ? array( __CLASS__, 'report_comment' ) : '__return_false', 99, 2 );
		}
		if ( $report ) {
			add_filter( 'pre_wp_mail', array( __CLASS__, 'swallow_mail' ), 99 );
		}
		if ( in_array( 'mail_all', $on, true ) ) {
			// Every e-mail counts as sent, so forms and plugins carry on, but none leaves the site.
			add_filter( 'pre_wp_mail', '__return_true', 100 );
		}
	}

	/**
	 * Comments: closed everywhere, hidden where they exist, gone from the backend.
	 */
	private static function comments_off() {
		add_filter( 'comments_open', '__return_false', 99 );
		add_filter( 'pings_open', '__return_false', 99 );
		add_filter( 'comments_array', '__return_empty_array', 99 );
		add_filter( 'feed_links_show_comments_feed', '__return_false', 99 );
		add_filter( 'rest_endpoints', array( __CLASS__, 'drop_comment_routes' ) );
		add_action( 'init', array( __CLASS__, 'drop_comment_support' ), 100 );
		add_action( 'template_redirect', array( __CLASS__, 'refuse_comment_feed' ), 1 );
		add_action( 'admin_menu', array( __CLASS__, 'hide_comment_pages' ), 99 );
		add_action( 'admin_init', array( __CLASS__, 'leave_comment_pages' ) );
		add_action( 'wp_dashboard_setup', array( __CLASS__, 'drop_comment_widget' ), 99 );
		add_action( 'wp_before_admin_bar_render', array( __CLASS__, 'drop_comment_node' ) );
	}

	/**
	 * Takes comments and trackbacks from every kind of content.
	 */
	public static function drop_comment_support() {
		foreach ( get_post_types() as $type ) {
			if ( post_type_supports( $type, 'comments' ) ) {
				remove_post_type_support( $type, 'comments' );
				remove_post_type_support( $type, 'trackbacks' );
			}
		}
	}

	/**
	 * Takes the comment routes out of the REST API.
	 *
	 * @param array $endpoints Routes.
	 * @return array
	 */
	public static function drop_comment_routes( $endpoints ) {
		foreach ( array_keys( $endpoints ) as $route ) {
			if ( 0 === strpos( $route, '/wp/v2/comments' ) ) {
				unset( $endpoints[ $route ] );
			}
		}
		return $endpoints;
	}

	/**
	 * Answers the feeds of comments with "not found".
	 */
	public static function refuse_comment_feed() {
		if ( is_comment_feed() ) {
			wp_die( esc_html__( 'Comments are switched off on this site.', 'lighthouse-connector' ), '', array( 'response' => 404 ) );
		}
	}

	/**
	 * Takes the comment area and its settings out of the menu.
	 */
	public static function hide_comment_pages() {
		remove_menu_page( 'edit-comments.php' );
		remove_submenu_page( 'options-general.php', 'options-discussion.php' );
	}

	/**
	 * Leads from the comment pages of the backend to the dashboard.
	 */
	public static function leave_comment_pages() {
		global $pagenow;
		if ( in_array( $pagenow, array( 'edit-comments.php', 'options-discussion.php' ), true ) && ! wp_doing_ajax() ) {
			wp_safe_redirect( admin_url() );
			exit;
		}
	}

	/**
	 * Takes the latest comments off the dashboard.
	 */
	public static function drop_comment_widget() {
		remove_meta_box( 'dashboard_recent_comments', 'dashboard', 'normal' );
	}

	/**
	 * Takes the comments out of the toolbar.
	 */
	public static function drop_comment_node() {
		global $wp_admin_bar;
		if ( is_object( $wp_admin_bar ) ) {
			$wp_admin_bar->remove_node( 'comments' );
		}
	}

	/**
	 * Turns a search request of a visitor into "not found".
	 *
	 * @param WP_Query $query Query.
	 */
	public static function refuse_search( $query ) {
		if ( is_admin() || ! $query->is_main_query() || ! $query->is_search() || ( defined( 'REST_REQUEST' ) && REST_REQUEST ) ) {
			return;
		}
		$query->is_search       = false;
		$query->query_vars['s'] = false;
		$query->query['s']      = false;
		$query->set_404();
		status_header( 404 );
		nocache_headers();
	}

	/**
	 * Takes the search widget away.
	 */
	public static function drop_search_widget() {
		unregister_widget( 'WP_Widget_Search' );
	}

	/**
	 * Lets only signed-in users use the REST API. The route of the connector stays open: its
	 * commands carry their own signature. A plugin names further open routes through the filter
	 * "lighthouse_connector_public_rest" (beginnings of routes such as "/my-plugin/v1/").
	 *
	 * @param WP_Error|null|true $result Result so far.
	 * @return WP_Error|null|true
	 */
	public static function guard_rest( $result ) {
		if ( is_wp_error( $result ) || is_user_logged_in() ) {
			return $result;
		}
		$route = isset( $GLOBALS['wp']->query_vars['rest_route'] ) ? '/' . ltrim( (string) $GLOBALS['wp']->query_vars['rest_route'], '/' ) : '/';
		$open  = array( '/lighthouse/v1/' );
		foreach ( self::rest_open() as $namespace ) {
			$open[] = '/' . trim( $namespace, '/' ) . '/';
		}
		$open = array_merge( $open, array_filter( (array) apply_filters( 'lighthouse_connector_public_rest', array() ), 'is_string' ) );
		foreach ( $open as $prefix ) {
			if ( '' !== $prefix && 0 === strpos( trailingslashit( $route ), $prefix ) ) {
				return $result;
			}
		}
		return new WP_Error( 'rest_not_logged_in', __( 'Only for signed-in users.', 'lighthouse-connector' ), array( 'status' => 401 ) );
	}

	/**
	 * The namespaces visitors may still use while the REST API is for signed-in users only.
	 *
	 * @return string[]
	 */
	public static function rest_open() {
		$list = LHC_State::g( 'rest_open' );
		return is_array( $list ) ? array_values( array_filter( array_map( 'strval', $list ), 'strlen' ) ) : array();
	}

	/**
	 * Cleans a list of namespaces: only those of plugins and themes that register routes.
	 *
	 * @param mixed $list Namespaces.
	 * @return string[]
	 */
	public static function clean_rest_open( $list ) {
		if ( ! is_array( $list ) ) {
			return array();
		}
		$known = array_keys( LHC_Rest_Map::namespace_options() );
		$out   = array();
		foreach ( $list as $namespace ) {
			$namespace = trim( (string) $namespace, '/ ' );
			if ( '' !== $namespace && in_array( $namespace, $known, true ) && ! in_array( $namespace, $out, true ) ) {
				$out[] = $namespace;
			}
		}
		return $out;
	}

	/**
	 * Takes Site Health out of the menu.
	 */
	public static function hide_site_health() {
		remove_submenu_page( 'tools.php', 'site-health.php' );
	}

	/**
	 * Takes Site Health off the dashboard.
	 */
	public static function drop_site_health_widget() {
		remove_meta_box( 'dashboard_site_health', 'dashboard', 'normal' );
	}

	/**
	 * Leads from the Site Health page to the dashboard.
	 */
	public static function leave_site_health() {
		global $pagenow;
		if ( 'site-health.php' === $pagenow && ! wp_doing_ajax() ) {
			wp_safe_redirect( admin_url() );
			exit;
		}
	}

	/**
	 * Takes the notices about a new WordPress version off the backend.
	 */
	public static function drop_update_nags() {
		remove_action( 'admin_notices', 'update_nag', 3 );
		remove_action( 'network_admin_notices', 'update_nag', 3 );
		remove_action( 'admin_notices', 'maintenance_nag', 10 );
	}

	/**
	 * Takes the numbers of pending updates out of menu and toolbar.
	 *
	 * @param array $data Counts and title.
	 * @return array
	 */
	public static function no_update_counts( $data ) {
		$data['counts'] = array(
			'plugins'      => 0,
			'themes'       => 0,
			'wordpress'    => 0,
			'translations' => 0,
			'total'        => 0,
		);
		$data['title']  = '';
		return $data;
	}

	/**
	 * Stops the e-mail to the administrator after a user reset the password.
	 */
	public static function drop_password_notice() {
		remove_action( 'after_password_reset', 'wp_password_change_notification' );
	}

	/* ------------------------------------------------------------------ reported e-mails */

	/**
	 * Reports an e-mail WordPress has written and marks it as not to be sent.
	 *
	 * @param string $kind  Kind of e-mail.
	 * @param mixed  $email The e-mail as WordPress hands it to its filters: subject and body or message.
	 * @return mixed The e-mail, unchanged.
	 */
	private static function report_mail( $kind, $email ) {
		if ( is_array( $email ) ) {
			$text = isset( $email['body'] ) ? $email['body'] : ( isset( $email['message'] ) ? $email['message'] : '' );
			LHC_Events::record(
				'mail',
				$kind,
				array(
					'subject' => isset( $email['subject'] ) ? wp_specialchars_decode( (string) $email['subject'], ENT_QUOTES ) : '',
					'text'    => (string) $text,
				)
			);
			self::$swallow = true;
		}
		return $email;
	}

	/**
	 * An e-mail about automatic updates.
	 *
	 * @param mixed $email E-mail.
	 * @return mixed
	 */
	public static function report_update_mail( $email ) {
		return self::report_mail( 'updates', $email );
	}

	/**
	 * The e-mail to the administrator about a new user.
	 *
	 * @param mixed $email E-mail.
	 * @return mixed
	 */
	public static function report_user_mail( $email ) {
		return self::report_mail( 'new_user', $email );
	}

	/**
	 * The e-mail to the administrator about a reset password.
	 *
	 * @param mixed $email E-mail.
	 * @return mixed
	 */
	public static function report_password_mail( $email ) {
		return self::report_mail( 'password_reset', $email );
	}

	/**
	 * A new comment: instead of the e-mails to author and moderator, one note goes to Lighthouse.
	 *
	 * @param bool $notify     Whether WordPress would send the e-mail.
	 * @param int  $comment_id Comment.
	 * @return bool Always false: no e-mail.
	 */
	public static function report_comment( $notify, $comment_id = 0 ) {
		static $seen = array();
		$comment     = $comment_id ? get_comment( $comment_id ) : null;
		if ( $comment && ! isset( $seen[ $comment->comment_ID ] ) ) {
			$seen[ $comment->comment_ID ] = true;
			$post                         = get_post( (int) $comment->comment_post_ID );
			LHC_Events::record(
				'mail',
				'comments',
				array(
					/* translators: %s: title of the post */
					'subject' => sprintf( __( 'New comment on “%s”', 'lighthouse-connector' ), $post ? get_the_title( $post ) : '' ),
					'text'    => $comment->comment_author . ":\n" . wp_strip_all_tags( (string) $comment->comment_content ),
				)
			);
		}
		return false;
	}

	/**
	 * Keeps a reported e-mail from being sent.
	 *
	 * @param null|bool $sent Result another filter set already.
	 * @return null|bool True for the reported e-mail: WordPress treats it as sent.
	 */
	public static function swallow_mail( $sent ) {
		if ( self::$swallow ) {
			self::$swallow = false;
			return true;
		}
		return $sent;
	}
}
