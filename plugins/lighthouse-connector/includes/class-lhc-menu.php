<?php
/**
 * Remembers the backend pages of the plugins, so that Lighthouse can open them directly.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * The menu of the backend exists only while a backend page is built. When an administrator
 * opens the backend, the pages the plugins added are noted with the plugin they belong to.
 * Lighthouse receives the list with the inventory and may then ask for exactly these pages
 * after a sign-in; any other target is refused.
 */
class LHC_Menu {

	const OPTION = 'lhc_admin_menu';
	const LIMIT  = 300;

	/**
	 * Hooks the capture into the backend.
	 */
	public static function init() {
		// The menu is complete and filtered for the current user once admin_init runs.
		add_action( 'admin_init', array( __CLASS__, 'capture' ), PHP_INT_MAX );
	}

	/**
	 * The noted pages.
	 *
	 * @return array[] Entries: plugin (slug), title, parent (title of the menu above), to (path below wp-admin).
	 */
	public static function items() {
		$saved = get_option( self::OPTION, array() );
		return is_array( $saved ) && isset( $saved['items'] ) && is_array( $saved['items'] ) ? $saved['items'] : array();
	}

	/**
	 * When the pages were noted last, 0 if never.
	 *
	 * @return int
	 */
	public static function noted_at() {
		$saved = get_option( self::OPTION, array() );
		return is_array( $saved ) && isset( $saved['at'] ) ? (int) $saved['at'] : 0;
	}

	/**
	 * Whether a target belongs to the noted pages.
	 *
	 * @param string $to Path below wp-admin.
	 * @return bool
	 */
	public static function allows( $to ) {
		if ( ! is_string( $to ) || '' === $to ) {
			return false;
		}
		foreach ( self::items() as $item ) {
			if ( isset( $item['to'] ) && $item['to'] === $to ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Notes the pages of the plugins, only for administrators: they see the complete menu.
	 */
	public static function capture() {
		if ( wp_doing_ajax() || ! current_user_can( 'activate_plugins' ) ) {
			return;
		}
		global $menu, $submenu;
		if ( ! is_array( $menu ) ) {
			return;
		}
		$items  = array();
		$titles = array();
		$owners = array();
		foreach ( $menu as $entry ) {
			if ( ! is_array( $entry ) || empty( $entry[2] ) ) {
				continue;
			}
			$slug            = (string) $entry[2];
			$titles[ $slug ] = self::clean( isset( $entry[0] ) ? $entry[0] : '' );
			if ( self::is_screen( $slug ) || '' === $titles[ $slug ] ) {
				continue;
			}
			$owner           = self::owner( get_plugin_page_hookname( $slug, '' ) );
			$owners[ $slug ] = $owner;
			if ( '' !== $owner ) {
				$items[] = array(
					'plugin' => $owner,
					'title'  => $titles[ $slug ],
					'parent' => '',
					'to'     => 'admin.php?page=' . $slug,
				);
			}
		}
		foreach ( is_array( $submenu ) ? $submenu : array() as $parent => $entries ) {
			$parent = (string) $parent;
			foreach ( (array) $entries as $entry ) {
				if ( ! is_array( $entry ) || empty( $entry[2] ) ) {
					continue;
				}
				$page  = (string) $entry[2];
				$title = self::clean( isset( $entry[0] ) ? $entry[0] : '' );
				// Screens of WordPress itself (files) are not pages of a plugin.
				if ( self::is_screen( $page ) || '' === $title ) {
					continue;
				}
				$owner = self::owner( get_plugin_page_hookname( $page, $parent ) );
				if ( '' === $owner && isset( $owners[ $parent ] ) ) {
					$owner = $owners[ $parent ];
				}
				if ( '' === $owner ) {
					continue;
				}
				$to = self::target( $parent, $page );
				if ( '' === $to ) {
					continue;
				}
				$items[] = array(
					'plugin' => $owner,
					'title'  => $title,
					'parent' => isset( $titles[ $parent ] ) ? $titles[ $parent ] : '',
					'to'     => $to,
				);
			}
		}
		// A top level page and its first sub page are usually the same screen.
		$seen = array();
		$out  = array();
		foreach ( $items as $item ) {
			if ( isset( $seen[ $item['to'] ] ) ) {
				continue;
			}
			$seen[ $item['to'] ] = true;
			$out[]               = $item;
			if ( count( $out ) >= self::LIMIT ) {
				break;
			}
		}
		$old = self::items();
		if ( $old !== $out || ! self::noted_at() ) {
			update_option(
				self::OPTION,
				array(
					'at'    => time(),
					'items' => $out,
				),
				false
			);
			// Lighthouse learns of new pages with the next report; a changed menu asks for one soon.
			if ( $old !== $out ) {
				LHC_Heartbeat::soon();
			}
		}
	}

	/**
	 * The path of a sub page below wp-admin, or "" when it cannot be opened that way.
	 *
	 * @param string $parent Slug of the menu above: a file of WordPress or the page of a plugin.
	 * @param string $page   Slug of the page.
	 * @return string
	 */
	private static function target( $parent, $page ) {
		if ( ! preg_match( '/^[A-Za-z0-9_.\-\/]{1,120}$/', $page ) ) {
			return '';
		}
		if ( ! self::is_screen( $parent ) ) {
			return 'admin.php?page=' . $page;
		}
		if ( preg_match( '/^([a-z][a-z0-9\-]{0,40}\.php)(\?post_type=([A-Za-z0-9_\-]{1,40}))?$/', $parent, $m ) ) {
			return $m[1] . '?' . ( isset( $m[3] ) && '' !== $m[3] ? 'post_type=' . $m[3] . '&' : '' ) . 'page=' . $page;
		}
		return '';
	}

	/**
	 * Whether a menu slug names a screen file of WordPress (edit.php, options-general.php?…)
	 * rather than the page of a plugin. Plugins may use file-like slugs such as "folder/page.php".
	 *
	 * @param string $slug Menu slug.
	 * @return bool
	 */
	private static function is_screen( $slug ) {
		return (bool) preg_match( '/^[a-z0-9\-]+\.php(\?.*)?$/', $slug );
	}

	/**
	 * The plugin whose code draws a page: the folder of the first callback of the page hook.
	 *
	 * @param string $hook Hook name of the page.
	 * @return string Plugin slug, or "".
	 */
	private static function owner( $hook ) {
		global $wp_filter;
		if ( ! $hook || empty( $wp_filter[ $hook ] ) || ! is_object( $wp_filter[ $hook ] ) ) {
			return '';
		}
		$base = trailingslashit( wp_normalize_path( WP_PLUGIN_DIR ) );
		foreach ( $wp_filter[ $hook ]->callbacks as $callbacks ) {
			foreach ( $callbacks as $callback ) {
				$file = self::file_of( isset( $callback['function'] ) ? $callback['function'] : null );
				if ( '' === $file ) {
					continue;
				}
				$file = wp_normalize_path( $file );
				if ( 0 !== strpos( $file, $base ) ) {
					continue;
				}
				$rest = substr( $file, strlen( $base ) );
				$dir  = strtok( $rest, '/' );
				if ( false === $dir || '' === $dir ) {
					continue;
				}
				return false === strpos( $rest, '/' ) ? basename( $dir, '.php' ) : $dir;
			}
		}
		return '';
	}

	/**
	 * The file that defines a callback.
	 *
	 * @param mixed $fn Callback.
	 * @return string
	 */
	private static function file_of( $fn ) {
		try {
			if ( is_string( $fn ) && false !== strpos( $fn, '::' ) ) {
				$fn = explode( '::', $fn, 2 );
			}
			if ( is_array( $fn ) && 2 === count( $fn ) ) {
				$ref = new ReflectionMethod( $fn[0], $fn[1] );
			} elseif ( $fn instanceof Closure || ( is_string( $fn ) && function_exists( $fn ) ) ) {
				$ref = new ReflectionFunction( $fn );
			} elseif ( is_object( $fn ) && method_exists( $fn, '__invoke' ) ) {
				$ref = new ReflectionMethod( $fn, '__invoke' );
			} else {
				return '';
			}
			$file = $ref->getFileName();
			return is_string( $file ) ? $file : '';
		} catch ( Throwable $e ) {
			return '';
		}
	}

	/**
	 * A menu title as text: without counters, markup and surrounding space.
	 *
	 * @param string $title Title as WordPress keeps it.
	 * @return string
	 */
	private static function clean( $title ) {
		// Counters such as pending updates or new entries are not part of the name.
		$title = preg_replace( '/<span\b[^>]*class=["\'][^"\']*(?:update-plugins|awaiting-mod|count|badge|bubble|pending)[^"\']*["\'][^>]*>.*?(?:<\/span>\s*)+/s', '', (string) $title );
		$title = trim( html_entity_decode( wp_strip_all_tags( (string) $title ), ENT_QUOTES, 'UTF-8' ) );
		return function_exists( 'mb_substr' ) ? mb_substr( $title, 0, 80 ) : substr( $title, 0, 80 );
	}
}
