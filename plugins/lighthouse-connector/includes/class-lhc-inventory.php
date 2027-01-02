<?php
/**
 * Inventory report.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Collects the facts Lighthouse shows about this site.
 */
class LHC_Inventory {

	/**
	 * Builds the report.
	 *
	 * @param bool $refresh Whether to ask WordPress.org for fresh update information first.
	 * @return array
	 */
	public static function report( $refresh = true ) {
		global $wpdb;

		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		require_once ABSPATH . 'wp-admin/includes/update.php';
		require_once ABSPATH . 'wp-admin/includes/theme.php';

		if ( $refresh ) {
			self::refresh_update_data();
		}

		$plugin_updates = get_site_transient( 'update_plugins' );
		$theme_updates  = get_site_transient( 'update_themes' );
		$owners         = LHC_State::owners();
		$slot           = LHC_State::slot();
		$connected      = LHC_State::paired_slots();
		wp_cache_delete( 'plugins', 'plugins' );

		$plugins = array();
		foreach ( get_plugins() as $file => $data ) {
			$slug   = self::slug_of( $file );
			$update = '';
			$source = 'other';
			if ( isset( $plugin_updates->response[ $file ]->new_version ) ) {
				$update = (string) $plugin_updates->response[ $file ]->new_version;
			}
			foreach ( array( 'response', 'no_update' ) as $list ) {
				if ( isset( $plugin_updates->{$list}[ $file ]->id ) && 0 === strpos( (string) $plugin_updates->{$list}[ $file ]->id, 'w.org/' ) ) {
					$source = 'wporg';
				}
			}
			if ( isset( $owners[ $slug ] ) && $owners[ $slug ] === $slot ) {
				$source = 'repository';
			} elseif ( isset( $owners[ $slug ] ) && in_array( $owners[ $slug ], $connected, true ) ) {
				// Delivered by another instance: this one may start an update, the package comes from there.
				$source = 'foreign';
			}
			$plugins[] = array(
				'file'     => $file,
				'slug'     => $slug,
				'name'     => wp_strip_all_tags( $data['Name'] ),
				'version'  => (string) $data['Version'],
				'active'   => is_plugin_active( $file ),
				'update'   => $update,
				'source'   => $source,
				// When the files were last written: an update replaces them, so this is about
				// the time the installed version arrived.
				'modified' => self::modified( $file ),
				// The page the plugin names for itself in its header.
				'uri'      => isset( $data['PluginURI'] ) ? esc_url_raw( (string) $data['PluginURI'], array( 'http', 'https' ) ) : '',
				// Who makes it and what it does, as its header says.
				'author'   => self::header_text( isset( $data['Author'] ) ? $data['Author'] : '', 200 ),
				'about'    => self::header_text( isset( $data['Description'] ) ? $data['Description'] : '', 400 ),
			);
		}

		$active_theme = get_stylesheet();
		$themes       = array();
		foreach ( wp_get_themes() as $slug => $theme ) {
			// Who delivered the theme: this instance, another one of the site, or nobody.
			$key    = LHC_Installer::theme_key( (string) $slug );
			$source = '';
			if ( isset( $owners[ $key ] ) && $owners[ $key ] === $slot ) {
				$source = 'repository';
			} elseif ( isset( $owners[ $key ] ) && in_array( $owners[ $key ], $connected, true ) ) {
				$source = 'foreign';
			}
			$themes[] = array(
				'slug'    => (string) $slug,
				'name'    => wp_strip_all_tags( $theme->get( 'Name' ) ),
				'version' => (string) $theme->get( 'Version' ),
				'active'  => $slug === $active_theme,
				'update'  => isset( $theme_updates->response[ $slug ]['new_version'] ) ? (string) $theme_updates->response[ $slug ]['new_version'] : '',
				'source'  => $source,
				'author'  => self::header_text( $theme->get( 'Author' ), 200 ),
				'about'   => self::header_text( $theme->get( 'Description' ), 400 ),
				'uri'     => esc_url_raw( (string) $theme->get( 'ThemeURI' ), array( 'http', 'https' ) ),
			);
		}

		$core_update = '';
		$core        = get_site_transient( 'update_core' );
		if ( isset( $core->updates ) && is_array( $core->updates ) ) {
			foreach ( $core->updates as $offer ) {
				if ( isset( $offer->response, $offer->current ) && 'upgrade' === $offer->response && version_compare( $offer->current, get_bloginfo( 'version' ), '>' ) ) {
					$core_update = (string) $offer->current;
					break;
				}
			}
		}

		$tech_id = LHC_Tech_User::id();
		$tech    = $tech_id ? get_userdata( $tech_id ) : null;
		$primary = LHC_State::is_primary();
		// The primary instance learns which other instances are connected: name, address,
		// capabilities. Every other instance only learns that it is not alone.
		$instances = array();
		foreach ( $connected as $other ) {
			if ( $other === $slot || ! $primary ) {
				continue;
			}
			$state       = LHC_State::state_of( $other );
			$instances[] = array(
				'id'           => $other,
				'name'         => isset( $state['instance_name'] ) ? (string) $state['instance_name'] : '',
				'host'         => (string) wp_parse_url( isset( $state['url'] ) ? (string) $state['url'] : '', PHP_URL_HOST ),
				'approved'     => ! isset( $state['approved'] ) || (bool) $state['approved'],
				'capabilities' => LHC_State::in_slot( $other, array( 'LHC_State', 'caps' ) ),
				'locked'       => ! empty( $state['caps_locked'] ),
				'paired_at'    => isset( $state['paired_at'] ) ? (int) $state['paired_at'] : 0,
			);
		}

		return array(
			'connector_version'   => LHC_VERSION,
			'wp_version'          => get_bloginfo( 'version' ),
			'php_version'         => PHP_VERSION,
			'db_version'          => method_exists( $wpdb, 'db_server_info' ) ? (string) $wpdb->db_server_info() : (string) $wpdb->db_version(),
			'server'              => isset( $_SERVER['SERVER_SOFTWARE'] ) ? sanitize_text_field( wp_unslash( $_SERVER['SERVER_SOFTWARE'] ) ) : '',
			'name'                => wp_specialchars_decode( get_bloginfo( 'name' ), ENT_QUOTES ),
			'site_url'            => site_url(),
			'home_url'            => home_url(),
			'locale'              => get_locale(),
			'timezone'            => wp_timezone_string(),
			'multisite'           => is_multisite(),
			'core_update'         => $core_update,
			'translation_updates' => count( wp_get_translation_updates() ),
			'translation_list'    => self::translation_list(),
			'capabilities'        => LHC_State::caps(),
			'caps_locked'         => LHC_State::caps_locked(),
			'role'                => $primary ? 'primary' : 'secondary',
			'shared'              => count( $connected ) > 1,
			'instances'           => $instances,
			'approval_required'   => $primary ? (bool) LHC_State::g( 'approval_required' ) : false,
			'settings_locked'     => LHC_State::settings_locked(),
			'tech_user'           => array(
				'exists' => (bool) $tech,
				'login'  => $tech ? $tech->user_login : '',
				'hidden' => LHC_Tech_User::is_hidden(),
			),
			'users'               => (int) count_users()['total_users'],
			'security'            => LHC_Security::facts(),
			'security_info'       => LHC_Security::info(),
			'security_scan'       => LHC_Security::last_scan(),
			'backups'             => LHC_Backups::status(),
			'proxy'               => LHC_Proxy::status(),
			'headers'             => LHC_Headers::report(),
			'site_uid'            => LHC_Shared::site_uid(),
			'shared_security'     => LHC_Shared::others(),
			'admin_menu'          => LHC_Menu::items(),
			'admin_menu_at'       => LHC_Menu::noted_at(),
			'staging'             => LHC_Staging::info(),
			'events'              => LHC_Events::for_report(),
			'activity'            => LHC_Activity::report(),
			'health'              => LHC_Health::for_report(),
			'rest'                => array(
				'only_signed_in' => LHC_Features::is_on( 'rest_guests' ),
				'open'           => LHC_Features::rest_open(),
				'owners'         => LHC_Rest_Map::for_report(),
			),
			'mode'                => LHC_Pull::mode(),
			'protected'           => LHC_Guard::is_protected(),
			// The recovery key belongs to the primary instance; others learn nothing about it.
			'recovery'            => LHC_State::is_primary() ? LHC_Recovery::report() : null,
			'unlocked_until'      => LHC_Guard::unlocked_until(),
			'cron'                => ( defined( 'DISABLE_WP_CRON' ) && DISABLE_WP_CRON ) ? 'system' : 'wp',
			'plugins'             => $plugins,
			'themes'              => $themes,
			'mu_plugins'          => self::mu_plugins(),
			'dropins'             => self::dropins(),
			'privacy_facts'       => self::privacy_facts(),
			'comments'            => LHC_Comments::summary(),
			// Updates other code hides from WordPress, and how old the update data is.
			'update_watch'        => LHC_Update_Watch::report(),
			'time'                => time(),
		);
	}

	/**
	 * A text from the header of a plugin or theme: without markup, shortened.
	 *
	 * @param mixed $text Header value.
	 * @param int   $max  Most characters.
	 * @return string
	 */
	private static function header_text( $text, $max ) {
		$text = trim( preg_replace( '/\s+/', ' ', wp_strip_all_tags( html_entity_decode( (string) $text, ENT_QUOTES, 'UTF-8' ) ) ) );
		return function_exists( 'mb_substr' ) ? mb_substr( $text, 0, $max ) : substr( $text, 0, $max );
	}

	/**
	 * The must-use plugins: they run without being switched on and are not in the plugin list.
	 *
	 * @return array
	 */
	private static function mu_plugins() {
		$out = array();
		foreach ( get_mu_plugins() as $file => $data ) {
			$out[] = array(
				'file'    => (string) $file,
				'name'    => self::header_text( '' !== $data['Name'] ? $data['Name'] : $file, 200 ),
				'version' => (string) $data['Version'],
				'author'  => self::header_text( $data['Author'], 200 ),
				'about'   => self::header_text( $data['Description'], 400 ),
			);
		}
		return $out;
	}

	/**
	 * The drop-ins in wp-content that replace parts of WordPress (cache, database, errors).
	 *
	 * @return array
	 */
	private static function dropins() {
		$out = array();
		foreach ( get_dropins() as $file => $data ) {
			$out[] = array(
				'file'    => (string) $file,
				'name'    => self::header_text( isset( $data['Name'] ) && '' !== $data['Name'] ? $data['Name'] : $file, 200 ),
				'version' => isset( $data['Version'] ) ? (string) $data['Version'] : '',
				'author'  => self::header_text( isset( $data['Author'] ) ? $data['Author'] : '', 200 ),
			);
		}
		return $out;
	}

	/**
	 * Settings of WordPress that matter for a privacy statement. Counts only, no persons.
	 *
	 * @return array
	 */
	private static function privacy_facts() {
		$roles = array();
		$users = count_users();
		foreach ( isset( $users['avail_roles'] ) && is_array( $users['avail_roles'] ) ? $users['avail_roles'] : array() as $role => $count ) {
			if ( $count > 0 && 'none' !== $role ) {
				$roles[ (string) $role ] = (int) $count;
			}
		}
		$policy = (int) get_option( 'wp_page_for_privacy_policy' );
		return array(
			'registration'        => (bool) get_option( 'users_can_register' ),
			'default_role'        => (string) get_option( 'default_role' ),
			'comments_open'       => 'open' === get_option( 'default_comment_status' ),
			'comments_signed_in'  => (bool) get_option( 'comment_registration' ),
			'comments_name_email' => (bool) get_option( 'require_name_email' ),
			'comments_cookies'    => (bool) get_option( 'show_comments_cookies_opt_in' ),
			'comments_count'      => (int) wp_count_comments()->total_comments,
			'avatars'             => (bool) get_option( 'show_avatars' ),
			'emoji_cdn'           => false !== has_action( 'wp_head', 'print_emoji_detection_script' ),
			'search_engines'      => (bool) get_option( 'blog_public' ),
			'privacy_page'        => $policy && 'publish' === get_post_status( $policy ) ? (string) get_permalink( $policy ) : '',
			'roles'               => $roles,
		);
	}

	/**
	 * Asks WordPress.org for update information when the cached data is older than an hour.
	 */
	private static function refresh_update_data() {
		// The age as stored: code that pretends a fresh check on reading must not stop it.
		$age = LHC_Update_Watch::age();
		if ( $age >= 0 && $age < HOUR_IN_SECONDS ) {
			return;
		}
		LHC_Update_Watch::unfiltered(
			function () {
				wp_version_check();
				wp_update_plugins();
				wp_update_themes();
			}
		);
	}

	/**
	 * Slug of a plugin: its folder, or the file name for single file plugins.
	 *
	 * @param string $file Plugin file relative to the plugins directory.
	 * @return string
	 */
	public static function slug_of( $file ) {
		$dir = dirname( $file );
		return ( '.' === $dir ) ? basename( $file, '.php' ) : $dir;
	}

	/**
	 * The language packs WordPress.org offers: what they belong to, language and date of the
	 * pack, so the offer can be checked in Lighthouse.
	 *
	 * @return array<int,array{type:string,slug:string,name:string,language:string,updated:string}>
	 */
	private static function translation_list() {
		$plugins = null;
		$out     = array();
		foreach ( array_slice( wp_get_translation_updates(), 0, 50 ) as $pack ) {
			$type = isset( $pack->type ) ? (string) $pack->type : '';
			$slug = isset( $pack->slug ) ? (string) $pack->slug : '';
			$name = $slug;
			if ( 'core' === $type ) {
				$name = 'WordPress';
			} elseif ( 'theme' === $type ) {
				$theme = wp_get_theme( $slug );
				$name  = $theme->exists() ? (string) $theme->get( 'Name' ) : $slug;
			} elseif ( 'plugin' === $type ) {
				if ( null === $plugins ) {
					if ( ! function_exists( 'get_plugins' ) ) {
						require_once ABSPATH . 'wp-admin/includes/plugin.php';
					}
					$plugins = get_plugins();
				}
				foreach ( $plugins as $file => $data ) {
					if ( dirname( $file ) === $slug || $file === $slug . '.php' ) {
						$name = (string) $data['Name'];
						break;
					}
				}
			}
			$out[] = array(
				'type'     => $type,
				'slug'     => $slug,
				'name'     => $name,
				'language' => isset( $pack->language ) ? (string) $pack->language : '',
				'updated'  => isset( $pack->updated ) ? (string) $pack->updated : '',
			);
		}
		return $out;
	}

	/**
	 * Time the main file of a plugin was last written, in seconds; 0 when it cannot be read.
	 *
	 * @param string $file Plugin file relative to the plugin directory.
	 * @return int
	 */
	private static function modified( $file ) {
		$path = WP_PLUGIN_DIR . '/' . $file;
		if ( validate_file( $file ) || ! is_file( $path ) ) {
			return 0;
		}
		$time = filemtime( $path );
		return $time ? (int) $time : 0;
	}
}
