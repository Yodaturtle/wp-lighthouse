<?php
/**
 * The settings of WordPress itself, offered through the settings interface.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Describes the settings WordPress shows under "Settings" as a provider of the
 * settings interface, so Lighthouse reads and changes them like those of a plugin.
 * The addresses of the site are shown but not changed: a wrong value would cut the
 * site off, also from Lighthouse.
 */
class LHC_Core_Settings {

	const SLUG = 'wordpress-core';

	/**
	 * Options stored as they are, by type.
	 */
	const TEXT_OPTIONS   = array( 'blogname', 'blogdescription', 'admin_email', 'date_format', 'time_format', 'ping_sites', 'moderation_keys', 'disallowed_keys', 'category_base', 'tag_base' );
	const BOOL_OPTIONS   = array( 'users_can_register', 'default_pingback_flag', 'require_name_email', 'comment_registration', 'close_comments_for_old_posts', 'show_comments_cookies_opt_in', 'thread_comments', 'page_comments', 'comments_notify', 'moderation_notify', 'comment_moderation', 'comment_previously_approved', 'show_avatars', 'thumbnail_crop', 'uploads_use_yearmonth_folders' );
	const NUMBER_OPTIONS = array( 'posts_per_page', 'posts_per_rss', 'close_comments_days_old', 'thread_comments_depth', 'comments_per_page', 'comment_max_links', 'thumbnail_size_w', 'thumbnail_size_h', 'medium_size_w', 'medium_size_h', 'large_size_w', 'large_size_h' );
	const SELECT_OPTIONS = array( 'default_role', 'start_of_week', 'default_category', 'default_post_format', 'show_on_front', 'page_on_front', 'page_for_posts', 'rss_use_excerpt', 'default_comments_page', 'comment_order', 'avatar_rating', 'avatar_default', 'wp_page_for_privacy_policy' );

	/**
	 * The common permalink structures and their labels.
	 *
	 * @return array<string,string>
	 */
	private static function permalinks() {
		return array(
			'/%year%/%monthnum%/%day%/%postname%/' => __( 'Day and name', 'lighthouse-connector' ),
			'/%year%/%monthnum%/%postname%/'       => __( 'Month and name', 'lighthouse-connector' ),
			'/archives/%post_id%'                  => __( 'Numeric', 'lighthouse-connector' ),
			'/%postname%/'                         => __( 'Post name', 'lighthouse-connector' ),
		);
	}

	/**
	 * Registers the provider in front of those of the plugins.
	 */
	public static function init() {
		add_filter( 'lighthouse_connector_settings', array( __CLASS__, 'provider' ), 1 );
	}

	/**
	 * Adds the provider.
	 *
	 * @param array $providers Providers.
	 * @return array
	 */
	public static function provider( $providers ) {
		$providers               = is_array( $providers ) ? $providers : array();
		$providers[ self::SLUG ] = array(
			'title'  => 'WordPress',
			'tabs'   => array(
				'general'    => __( 'General', 'lighthouse-connector' ),
				'writing'    => __( 'Writing', 'lighthouse-connector' ),
				'reading'    => __( 'Reading', 'lighthouse-connector' ),
				'discussion' => __( 'Discussion', 'lighthouse-connector' ),
				'media'      => __( 'Media', 'lighthouse-connector' ),
				'permalinks' => 'Permalinks',
				'privacy'    => __( 'Privacy', 'lighthouse-connector' ),
			),
			'fields' => self::fields(),
			'get'    => array( __CLASS__, 'values' ),
			'set'    => array( __CLASS__, 'save' ),
		);
		return $providers;
	}

	/**
	 * Pages of the site as options.
	 *
	 * @param string $none Label of "no page".
	 * @return array
	 */
	private static function pages( $none ) {
		$options = array( '0' => $none );
		foreach ( get_pages(
			array(
				'number'      => 400,
				'post_status' => 'publish',
			)
		) as $page ) {
			$options[ (string) $page->ID ] = '' !== $page->post_title ? $page->post_title : '#' . $page->ID;
		}
		return $options;
	}

	/**
	 * Time zones as WordPress offers them: places and fixed offsets.
	 *
	 * @return array
	 */
	private static function timezones() {
		$options = array();
		foreach ( timezone_identifiers_list() as $zone ) {
			$options[ $zone ] = str_replace( '_', ' ', $zone );
		}
		for ( $hours = -12; $hours <= 14; $hours++ ) {
			if ( 0 !== $hours ) {
				$options[ 'UTC' . ( $hours > 0 ? '+' : '' ) . $hours ] = 'UTC' . ( $hours > 0 ? '+' : '' ) . $hours;
			}
		}
		return $options;
	}

	/**
	 * Field definitions.
	 *
	 * @return array
	 */
	private static function fields() {
		$roles = array();
		foreach ( wp_roles()->get_names() as $role => $name ) {
			$roles[ $role ] = translate_user_role( $name );
		}
		$languages = array( '' => 'English (United States)' );
		foreach ( get_available_languages() as $locale ) {
			$languages[ $locale ] = $locale;
		}
		$categories = array();
		foreach ( get_categories(
			array(
				'hide_empty' => false,
				'number'     => 400,
			)
		) as $category ) {
			$categories[ (string) $category->term_id ] = $category->name;
		}
		$formats = array( '0' => 'Standard' );
		foreach ( get_post_format_strings() as $format => $label ) {
			if ( 'standard' !== $format ) {
				$formats[ $format ] = $label;
			}
		}
		$structure  = (string) get_option( 'permalink_structure' );
		$permalinks = self::permalinks();
		if ( '' === $structure ) {
			// Offered only while it is in use: Lighthouse reaches a site with pretty permalinks through them.
			$permalinks = array( '' => __( 'Plain', 'lighthouse-connector' ) ) + $permalinks;
		}
		$permalinks['custom'] = __( 'Custom structure', 'lighthouse-connector' );
		$from_page            = array(
			'field' => 'show_on_front',
			'is'    => 'page',
		);

		return array(
			// General.
			array(
				'key'       => 'blogname',
				'label'     => __( 'Site title', 'lighthouse-connector' ),
				'type'      => 'text',
				'tab'       => 'general',
				'maxlength' => 200,
			),
			array(
				'key'       => 'blogdescription',
				'label'     => __( 'Tagline', 'lighthouse-connector' ),
				'type'      => 'text',
				'tab'       => 'general',
				'maxlength' => 300,
			),
			array(
				'key'   => 'siteurl',
				'label' => __( 'WordPress address (URL)', 'lighthouse-connector' ),
				'type'  => 'info',
				'tab'   => 'general',
				'width' => 'half',
			),
			array(
				'key'   => 'home',
				'label' => __( 'Site address (URL)', 'lighthouse-connector' ),
				'type'  => 'info',
				'tab'   => 'general',
				'width' => 'half',
			),
			array(
				'key'      => 'admin_email',
				'label'    => __( 'Administration email address', 'lighthouse-connector' ),
				'type'     => 'email',
				'tab'      => 'general',
				'required' => true,
				'help'     => __( 'Takes effect at once, without a confirmation email.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'users_can_register',
				'label'   => __( 'Anyone can register', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'general',
				'section' => __( 'Membership', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'default_role',
				'label'   => __( 'New user default role', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'general',
				'section' => __( 'Membership', 'lighthouse-connector' ),
				'options' => $roles,
			),
			array(
				'key'     => 'WPLANG',
				'label'   => __( 'Site language', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'general',
				'section' => __( 'Language and time', 'lighthouse-connector' ),
				'options' => $languages,
				'help'    => __( 'The installed languages are available.', 'lighthouse-connector' ),
				'width'   => 'half',
			),
			array(
				'key'     => 'timezone',
				'label'   => __( 'Timezone', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'general',
				'section' => __( 'Language and time', 'lighthouse-connector' ),
				'options' => self::timezones(),
				'width'   => 'half',
			),
			array(
				'key'         => 'date_format',
				'label'       => __( 'Date format', 'lighthouse-connector' ),
				'type'        => 'text',
				'tab'         => 'general',
				'section'     => __( 'Language and time', 'lighthouse-connector' ),
				'placeholder' => 'j. F Y',
				'width'       => 'half',
				'maxlength'   => 40,
			),
			array(
				'key'         => 'time_format',
				'label'       => __( 'Time format', 'lighthouse-connector' ),
				'type'        => 'text',
				'tab'         => 'general',
				'section'     => __( 'Language and time', 'lighthouse-connector' ),
				'placeholder' => 'G:i',
				'width'       => 'half',
				'maxlength'   => 40,
			),
			array(
				'key'     => 'start_of_week',
				'label'   => __( 'Week starts on', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'general',
				'section' => __( 'Language and time', 'lighthouse-connector' ),
				'width'   => 'half',
				'options' => array(
					'1' => __( 'Monday', 'lighthouse-connector' ),
					'2' => __( 'Tuesday', 'lighthouse-connector' ),
					'3' => __( 'Wednesday', 'lighthouse-connector' ),
					'4' => __( 'Thursday', 'lighthouse-connector' ),
					'5' => __( 'Friday', 'lighthouse-connector' ),
					'6' => __( 'Saturday', 'lighthouse-connector' ),
					'0' => __( 'Sunday', 'lighthouse-connector' ),
				),
			),

			// Writing.
			array(
				'key'     => 'default_category',
				'label'   => __( 'Default post category', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'writing',
				'options' => $categories,
				'width'   => 'half',
			),
			array(
				'key'     => 'default_post_format',
				'label'   => __( 'Default post format', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'writing',
				'options' => $formats,
				'width'   => 'half',
			),
			array(
				'key'   => 'ping_sites',
				'label' => __( 'Update services', 'lighthouse-connector' ),
				'type'  => 'textarea',
				'tab'   => 'writing',
				'rows'  => 3,
				'help'  => __( 'One address per line.', 'lighthouse-connector' ),
			),

			// Reading.
			array(
				'key'     => 'show_on_front',
				'label'   => __( 'Your homepage displays', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'reading',
				'options' => array(
					'posts' => __( 'Your latest posts', 'lighthouse-connector' ),
					'page'  => __( 'A static page', 'lighthouse-connector' ),
				),
			),
			array(
				'key'     => 'page_on_front',
				'label'   => __( 'Homepage', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'reading',
				'options' => self::pages( __( '– none –', 'lighthouse-connector' ) ),
				'show_if' => $from_page,
				'width'   => 'half',
			),
			array(
				'key'     => 'page_for_posts',
				'label'   => __( 'Posts page', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'reading',
				'options' => self::pages( __( '– none –', 'lighthouse-connector' ) ),
				'show_if' => $from_page,
				'width'   => 'half',
			),
			array(
				'key'   => 'posts_per_page',
				'label' => __( 'Posts per page', 'lighthouse-connector' ),
				'type'  => 'number',
				'tab'   => 'reading',
				'min'   => 1,
				'max'   => 500,
				'width' => 'half',
			),
			array(
				'key'   => 'posts_per_rss',
				'label' => __( 'Items in the feed', 'lighthouse-connector' ),
				'type'  => 'number',
				'tab'   => 'reading',
				'min'   => 1,
				'max'   => 500,
				'width' => 'half',
			),
			array(
				'key'     => 'rss_use_excerpt',
				'label'   => __( 'Posts in the feed', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'reading',
				'options' => array(
					'0' => __( 'Full text', 'lighthouse-connector' ),
					'1' => __( 'Excerpt', 'lighthouse-connector' ),
				),
			),
			array(
				'key'   => 'discourage_search',
				'label' => __( 'Discourage search engines from indexing this site', 'lighthouse-connector' ),
				'type'  => 'bool',
				'tab'   => 'reading',
			),

			// Discussion.
			array(
				'key'     => 'default_pingback_flag',
				'label'   => __( 'Notify linked blogs about new posts', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'New posts', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'default_ping_status',
				'label'   => __( 'Allow pingbacks and trackbacks', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'New posts', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'default_comment_status',
				'label'   => __( 'Allow comments', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'New posts', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'require_name_email',
				'label'   => __( 'Require name and email', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'comment_registration',
				'label'   => __( 'Only signed-in users may comment', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'close_comments_for_old_posts',
				'label'   => __( 'Close comments on older posts', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'close_comments_days_old',
				'label'   => __( 'Close after', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 3650,
				'unit'    => __( 'days', 'lighthouse-connector' ),
				'show_if' => array(
					'field' => 'close_comments_for_old_posts',
					'is'    => true,
				),
			),
			array(
				'key'     => 'show_comments_cookies_opt_in',
				'label'   => __( 'Offer consent to store the details', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'thread_comments',
				'label'   => __( 'Threaded comments', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'thread_comments_depth',
				'label'   => __( 'levels', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
				'min'     => 2,
				'max'     => 10,
				'show_if' => array(
					'field' => 'thread_comments',
					'is'    => true,
				),
			),
			array(
				'key'     => 'page_comments',
				'label'   => __( 'Break comments into pages', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'comments_per_page',
				'label'   => __( 'Comments per page', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
				'min'     => 1,
				'max'     => 1000,
				'width'   => 'half',
				'show_if' => array(
					'field' => 'page_comments',
					'is'    => true,
				),
			),
			array(
				'key'     => 'default_comments_page',
				'label'   => __( 'Shown first', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
				'width'   => 'half',
				'options' => array(
					'newest' => __( 'Last page', 'lighthouse-connector' ),
					'oldest' => __( 'First page', 'lighthouse-connector' ),
				),
				'show_if' => array(
					'field' => 'page_comments',
					'is'    => true,
				),
			),
			array(
				'key'     => 'comment_order',
				'label'   => __( 'Order', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'discussion',
				'section' => __( 'Comments', 'lighthouse-connector' ),
				'options' => array(
					'asc'  => __( 'Oldest first', 'lighthouse-connector' ),
					'desc' => __( 'Newest first', 'lighthouse-connector' ),
				),
			),
			array(
				'key'     => 'comments_notify',
				'label'   => __( 'Email on every new comment', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'moderation_notify',
				'label'   => __( 'Email when a comment awaits moderation', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'comment_moderation',
				'label'   => __( 'Approve every comment manually', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'comment_previously_approved',
				'label'   => __( 'Author needs a previously approved comment', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'comment_max_links',
				'label'   => __( 'Hold in the queue from', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 100,
				'unit'    => __( 'links', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'moderation_keys',
				'label'   => __( 'Words for the moderation queue', 'lighthouse-connector' ),
				'type'    => 'textarea',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
				'rows'    => 4,
				'help'    => __( 'One word or IP address per line.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'disallowed_keys',
				'label'   => __( 'Words for the trash', 'lighthouse-connector' ),
				'type'    => 'textarea',
				'tab'     => 'discussion',
				'section' => __( 'Notification and moderation', 'lighthouse-connector' ),
				'rows'    => 4,
				'help'    => __( 'One word or IP address per line.', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'show_avatars',
				'label'   => __( 'Show avatars', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'discussion',
				'section' => __( 'Avatars', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'avatar_rating',
				'label'   => __( 'Maximum rating', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'discussion',
				'section' => __( 'Avatars', 'lighthouse-connector' ),
				'width'   => 'half',
				'options' => array(
					'G'  => __( 'G – suitable for all audiences', 'lighthouse-connector' ),
					'PG' => __( 'PG – from 13', 'lighthouse-connector' ),
					'R'  => __( 'R – from 17', 'lighthouse-connector' ),
					'X'  => __( 'X – adults only', 'lighthouse-connector' ),
				),
				'show_if' => array(
					'field' => 'show_avatars',
					'is'    => true,
				),
			),
			array(
				'key'     => 'avatar_default',
				'label'   => __( 'Default avatar', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'discussion',
				'section' => __( 'Avatars', 'lighthouse-connector' ),
				'width'   => 'half',
				'options' => array(
					'mystery'          => __( 'Mystery person', 'lighthouse-connector' ),
					'blank'            => __( 'Blank', 'lighthouse-connector' ),
					'gravatar_default' => __( 'Gravatar logo', 'lighthouse-connector' ),
					'identicon'        => 'Identicon',
					'wavatar'          => 'Wavatar',
					'monsterid'        => 'MonsterID',
					'retro'            => 'Retro',
					'robohash'         => 'RoboHash',
				),
				'show_if' => array(
					'field' => 'show_avatars',
					'is'    => true,
				),
			),

			// Media.
			array(
				'key'     => 'thumbnail_size_w',
				'label'   => __( 'Thumbnail width', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 10000,
				'unit'    => 'px',
				'width'   => 'half',
			),
			array(
				'key'     => 'thumbnail_size_h',
				'label'   => __( 'Thumbnail height', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 10000,
				'unit'    => 'px',
				'width'   => 'half',
			),
			array(
				'key'     => 'thumbnail_crop',
				'label'   => __( 'Crop thumbnail to exact dimensions', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
			),
			array(
				'key'     => 'medium_size_w',
				'label'   => __( 'Medium size max width', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 10000,
				'unit'    => 'px',
				'width'   => 'half',
			),
			array(
				'key'     => 'medium_size_h',
				'label'   => __( 'Medium size max height', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 10000,
				'unit'    => 'px',
				'width'   => 'half',
			),
			array(
				'key'     => 'large_size_w',
				'label'   => __( 'Large size max width', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 10000,
				'unit'    => 'px',
				'width'   => 'half',
			),
			array(
				'key'     => 'large_size_h',
				'label'   => __( 'Large size max height', 'lighthouse-connector' ),
				'type'    => 'number',
				'tab'     => 'media',
				'section' => __( 'Image sizes', 'lighthouse-connector' ),
				'min'     => 0,
				'max'     => 10000,
				'unit'    => 'px',
				'width'   => 'half',
			),
			array(
				'key'     => 'uploads_use_yearmonth_folders',
				'label'   => __( 'Organize uploads into month- and year-based folders', 'lighthouse-connector' ),
				'type'    => 'bool',
				'tab'     => 'media',
				'section' => __( 'Files', 'lighthouse-connector' ),
			),

			// Permalinks.
			array(
				'key'     => 'permalink_choice',
				'label'   => __( 'Structure', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'permalinks',
				'options' => $permalinks,
			),
			array(
				'key'         => 'permalink_custom',
				'label'       => __( 'Custom structure', 'lighthouse-connector' ),
				'type'        => 'text',
				'tab'         => 'permalinks',
				'placeholder' => '/%category%/%postname%/',
				'maxlength'   => 200,
				'show_if'     => array(
					'field' => 'permalink_choice',
					'is'    => 'custom',
				),
			),
			array(
				'key'       => 'category_base',
				'label'     => __( 'Category base', 'lighthouse-connector' ),
				'type'      => 'text',
				'tab'       => 'permalinks',
				'section'   => 'Optional',
				'width'     => 'half',
				'maxlength' => 100,
			),
			array(
				'key'       => 'tag_base',
				'label'     => __( 'Tag base', 'lighthouse-connector' ),
				'type'      => 'text',
				'tab'       => 'permalinks',
				'section'   => 'Optional',
				'width'     => 'half',
				'maxlength' => 100,
			),

			// Privacy.
			array(
				'key'     => 'wp_page_for_privacy_policy',
				'label'   => __( 'Privacy policy page', 'lighthouse-connector' ),
				'type'    => 'select',
				'tab'     => 'privacy',
				'options' => self::pages( __( '– none –', 'lighthouse-connector' ) ),
			),
		);
	}

	/**
	 * Current values.
	 *
	 * @return array
	 */
	public static function values() {
		$values = array(
			'siteurl' => (string) get_option( 'siteurl' ),
			'home'    => (string) get_option( 'home' ),
			'WPLANG'  => (string) get_option( 'WPLANG', '' ),
		);
		foreach ( self::TEXT_OPTIONS as $option ) {
			$values[ $option ] = (string) get_option( $option, '' );
		}
		foreach ( self::BOOL_OPTIONS as $option ) {
			$values[ $option ] = (bool) get_option( $option );
		}
		foreach ( self::NUMBER_OPTIONS as $option ) {
			$values[ $option ] = (int) get_option( $option );
		}
		foreach ( self::SELECT_OPTIONS as $option ) {
			$values[ $option ] = (string) get_option( $option, '' );
		}
		if ( '' === $values['default_post_format'] ) {
			$values['default_post_format'] = '0';
		}
		foreach ( array( 'page_on_front', 'page_for_posts', 'wp_page_for_privacy_policy' ) as $option ) {
			$values[ $option ] = (string) (int) $values[ $option ];
		}
		$values['rss_use_excerpt']        = get_option( 'rss_use_excerpt' ) ? '1' : '0';
		$values['discourage_search']      = ! get_option( 'blog_public' );
		$values['default_ping_status']    = 'open' === get_option( 'default_ping_status' );
		$values['default_comment_status'] = 'open' === get_option( 'default_comment_status' );

		$zone = (string) get_option( 'timezone_string', '' );
		if ( '' === $zone ) {
			$offset = (float) get_option( 'gmt_offset', 0 );
			$zone   = 0.0 === $offset ? 'UTC' : 'UTC' . ( $offset > 0 ? '+' : '' ) . ( (int) $offset == $offset ? (int) $offset : $offset ); // phpcs:ignore Universal.Operators.StrictComparisons.LooseEqual -- whole number test.
		}
		$values['timezone'] = $zone;

		$structure                  = (string) get_option( 'permalink_structure' );
		$values['permalink_choice'] = ( '' === $structure || isset( self::permalinks()[ $structure ] ) ) ? $structure : 'custom';
		$values['permalink_custom'] = 'custom' === $values['permalink_choice'] ? $structure : '';
		return $values;
	}

	/**
	 * Saves validated values. WordPress cleans every option itself on the way in.
	 *
	 * @param array $values Field key => value.
	 * @return true|WP_Error
	 */
	public static function save( $values ) {
		// A change of the administrator address is taken over at once; nobody is written to.
		add_filter( 'send_site_admin_email_change_email', '__return_false', 999 );

		foreach ( $values as $key => $value ) {
			if ( in_array( $key, self::TEXT_OPTIONS, true ) || in_array( $key, self::NUMBER_OPTIONS, true ) || in_array( $key, self::SELECT_OPTIONS, true ) ) {
				if ( in_array( $key, array( 'category_base', 'tag_base' ), true ) ) {
					continue; // Saved with the permalinks below.
				}
				update_option( $key, $value );
			} elseif ( in_array( $key, self::BOOL_OPTIONS, true ) ) {
				update_option( $key, $value ? 1 : 0 );
			} elseif ( 'WPLANG' === $key ) {
				update_option( 'WPLANG', $value );
			} elseif ( 'discourage_search' === $key ) {
				update_option( 'blog_public', $value ? 0 : 1 );
			} elseif ( 'default_ping_status' === $key || 'default_comment_status' === $key ) {
				update_option( $key, $value ? 'open' : 'closed' );
			} elseif ( 'timezone' === $key ) {
				if ( preg_match( '/^UTC([+-]\d{1,2})$/', (string) $value, $m ) ) {
					update_option( 'timezone_string', '' );
					update_option( 'gmt_offset', (int) $m[1] );
				} else {
					update_option( 'timezone_string', $value );
				}
			}
		}
		remove_filter( 'send_site_admin_email_change_email', '__return_false', 999 );

		$permalinks = array_intersect_key( $values, array_flip( array( 'permalink_choice', 'permalink_custom', 'category_base', 'tag_base' ) ) );
		return $permalinks ? self::save_permalinks( $permalinks ) : true;
	}

	/**
	 * Changes the permalink structure and writes the rewrite rules.
	 *
	 * @param array $values Values of the permalink fields that were sent.
	 * @return true|WP_Error
	 */
	private static function save_permalinks( array $values ) {
		global $wp_rewrite;
		$current = (string) get_option( 'permalink_structure' );
		$choice  = isset( $values['permalink_choice'] ) ? (string) $values['permalink_choice'] : ( ( '' === $current || isset( self::permalinks()[ $current ] ) ) ? $current : 'custom' );
		if ( 'custom' === $choice ) {
			$structure = isset( $values['permalink_custom'] ) ? trim( (string) $values['permalink_custom'] ) : $current;
			if ( '' === $structure || false === strpos( $structure, '%' ) ) {
				return new WP_Error( 'lhc_value', __( 'The custom structure needs at least one placeholder, for example %postname%.', 'lighthouse-connector' ) );
			}
			$structure = '/' . ltrim( preg_replace( '#/+#', '/', str_replace( '#', '', $structure ) ), '/' );
		} else {
			$structure = $choice;
		}
		if ( '' === $structure && '' !== $current ) {
			return new WP_Error( 'lhc_value', __( 'Plain permalinks cannot be set from Lighthouse.', 'lighthouse-connector' ) );
		}
		if ( $structure !== $current ) {
			$wp_rewrite->set_permalink_structure( $structure );
		}
		if ( array_key_exists( 'category_base', $values ) ) {
			$wp_rewrite->set_category_base( self::base( $values['category_base'] ) );
		}
		if ( array_key_exists( 'tag_base', $values ) ) {
			$wp_rewrite->set_tag_base( self::base( $values['tag_base'] ) );
		}
		require_once ABSPATH . 'wp-admin/includes/file.php';
		require_once ABSPATH . 'wp-admin/includes/misc.php';
		flush_rewrite_rules( true );
		return true;
	}

	/**
	 * A base for category or tag addresses as WordPress stores it.
	 *
	 * @param mixed $value Raw value.
	 * @return string
	 */
	private static function base( $value ) {
		$value = trim( preg_replace( '#/+#', '/', str_replace( '#', '', (string) $value ) ), '/' );
		return '' === $value ? '' : '/' . $value;
	}
}
