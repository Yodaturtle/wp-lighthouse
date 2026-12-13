<?php
/**
 * Updates from the Lighthouse repository in the plugin list of WordPress.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Plugins and themes that come from the Lighthouse repository show their updates in the normal
 * lists of WordPress and can be updated there like any other plugin or theme. The list of available
 * versions is signed by Lighthouse; the package is requested only when an update starts
 * and is checked like a package that Lighthouse distributes (size, hash, signature).
 * For these plugins Lighthouse is authoritative: updates from WordPress.org are hidden.
 */
class LHC_Updates {

	const CATALOG = 'lhc_catalog';
	const SCHEME  = 'lighthouse://';
	const MAX_AGE = 3600;

	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_filter( 'site_transient_update_plugins', array( __CLASS__, 'inject' ) );
		add_filter( 'pre_set_site_transient_update_plugins', array( __CLASS__, 'on_check' ) );
		add_filter( 'upgrader_pre_download', array( __CLASS__, 'pre_download' ), 10, 3 );
		add_filter( 'plugins_api', array( __CLASS__, 'info' ), 10, 3 );
		add_filter( 'site_transient_update_themes', array( __CLASS__, 'themes' ) );
		add_filter( 'pre_set_site_transient_update_themes', array( __CLASS__, 'on_check_themes' ) );
	}

	/**
	 * Whether repository updates are shown on this site.
	 *
	 * @return bool
	 */
	public static function enabled() {
		return LHC_State::any_paired() && ! lhc_is_disabled() && (bool) LHC_State::g( 'show_updates' );
	}

	/**
	 * Stored catalog.
	 *
	 * @return array{stamp:string,fetched:int,plugins:array,themes:array}
	 */
	private static function catalog() {
		$catalog = get_option( LHC_State::name( self::CATALOG ), array() );
		$catalog = is_array( $catalog ) ? $catalog : array();
		return array(
			'stamp'   => isset( $catalog['stamp'] ) ? (string) $catalog['stamp'] : '',
			'fetched' => isset( $catalog['fetched'] ) ? (int) $catalog['fetched'] : 0,
			'plugins' => isset( $catalog['plugins'] ) && is_array( $catalog['plugins'] ) ? $catalog['plugins'] : array(),
			'themes'  => isset( $catalog['themes'] ) && is_array( $catalog['themes'] ) ? $catalog['themes'] : array(),
		);
	}

	/**
	 * Called with the catalog stamp Lighthouse reports in its signed answers. A changed stamp
	 * means new versions or a changed channel, so the catalog is loaded again.
	 *
	 * @param string $stamp Stamp from Lighthouse.
	 */
	public static function stamp_seen( $stamp ) {
		if ( self::enabled() && LHC_State::is_paired() && '' !== (string) $stamp && self::catalog()['stamp'] !== (string) $stamp ) {
			self::refresh();
		}
	}

	/**
	 * Installed plugins with their versions.
	 *
	 * @return array<string,array{slug:string,version:string}>
	 */
	private static function installed() {
		if ( ! function_exists( 'get_plugins' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		$out = array();
		foreach ( get_plugins() as $file => $data ) {
			$out[ $file ] = array(
				'slug'    => LHC_Inventory::slug_of( $file ),
				'version' => (string) $data['Version'],
			);
		}
		return $out;
	}

	/**
	 * Installed themes with their versions, by folder.
	 *
	 * @return array<string,string>
	 */
	private static function installed_themes() {
		$out = array();
		foreach ( wp_get_themes() as $stylesheet => $theme ) {
			$out[ (string) $stylesheet ] = (string) $theme->get( 'Version' );
		}
		return $out;
	}

	/**
	 * An entry of the catalog as the site keeps it.
	 *
	 * @param array  $entry Entry from Lighthouse.
	 * @param string $slug  Slug or folder.
	 * @return array
	 */
	private static function entry( array $entry, $slug ) {
		return array(
			'slug'         => (string) $slug,
			'name'         => sanitize_text_field( (string) ( isset( $entry['name'] ) ? $entry['name'] : $slug ) ),
			'version'      => sanitize_text_field( (string) $entry['version'] ),
			'requires'     => sanitize_text_field( (string) ( isset( $entry['requires'] ) ? $entry['requires'] : '' ) ),
			'requires_php' => sanitize_text_field( (string) ( isset( $entry['requires_php'] ) ? $entry['requires_php'] : '' ) ),
			'author'       => sanitize_text_field( (string) ( isset( $entry['author'] ) ? $entry['author'] : '' ) ),
			'description'  => sanitize_textarea_field( (string) ( isset( $entry['description'] ) ? $entry['description'] : '' ) ),
			'changelog'    => sanitize_textarea_field( (string) ( isset( $entry['changelog'] ) ? $entry['changelog'] : '' ) ),
		);
	}

	/**
	 * Asks Lighthouse which installed plugins and themes come from its repository and which
	 * version this site may get.
	 *
	 * @return true|WP_Error
	 */
	public static function refresh() {
		if ( ! self::enabled() || ! LHC_State::is_paired() || ! LHC_State::is_approved() ) {
			return new WP_Error( 'lhc_off', __( 'Updates from Lighthouse are switched off.', 'lighthouse-connector' ) );
		}
		$plugins = array();
		foreach ( self::installed() as $file => $p ) {
			$plugins[] = array(
				'file'    => $file,
				'slug'    => $p['slug'],
				'version' => $p['version'],
			);
		}
		$themes = array();
		foreach ( self::installed_themes() as $stylesheet => $version ) {
			$themes[] = array(
				'stylesheet' => $stylesheet,
				'version'    => $version,
			);
		}
		$answer = self::request(
			'catalog',
			array(
				'plugins' => $plugins,
				'themes'  => $themes,
			)
		);
		if ( is_wp_error( $answer ) ) {
			return $answer;
		}
		$slug_pattern = '/^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$/';
		$list         = array();
		foreach ( isset( $answer['plugins'] ) && is_array( $answer['plugins'] ) ? $answer['plugins'] : array() as $entry ) {
			if ( ! is_array( $entry ) || empty( $entry['file'] ) || empty( $entry['slug'] ) || empty( $entry['version'] )
				|| ! preg_match( $slug_pattern, (string) $entry['slug'] ) ) {
				continue;
			}
			$list[ (string) $entry['file'] ] = self::entry( $entry, (string) $entry['slug'] );
		}
		$theme_list = array();
		foreach ( isset( $answer['themes'] ) && is_array( $answer['themes'] ) ? $answer['themes'] : array() as $entry ) {
			if ( ! is_array( $entry ) || empty( $entry['stylesheet'] ) || empty( $entry['version'] ) || ! preg_match( $slug_pattern, (string) $entry['stylesheet'] ) ) {
				continue;
			}
			$theme_list[ (string) $entry['stylesheet'] ] = self::entry( $entry, (string) $entry['stylesheet'] );
		}
		$value = array(
			'stamp'   => isset( $answer['stamp'] ) ? (string) $answer['stamp'] : '',
			'fetched' => time(),
			'plugins' => $list,
			'themes'  => $theme_list,
		);
		$name  = LHC_State::name( self::CATALOG );
		if ( false === get_option( $name, false ) ) {
			add_option( $name, $value, '', false );
		} else {
			update_option( $name, $value, false );
		}
		return true;
	}

	/**
	 * What the connected instances offer for the installed plugins: file => entry with the slot
	 * it comes from. A plugin an instance delivered is only ever taken from that instance;
	 * for the others the primary instance comes first.
	 *
	 * @return array<string,array>
	 */
	public static function offers() {
		$out = array();
		foreach ( LHC_State::paired_slots( true ) as $slot ) {
			$catalog = LHC_State::in_slot(
				$slot,
				function () {
					return self::catalog()['plugins'];
				}
			);
			foreach ( $catalog as $file => $entry ) {
				$owner = LHC_State::owner( $entry['slug'] );
				if ( isset( $out[ $file ] ) || ( $owner && $owner !== $slot && in_array( $owner, LHC_State::paired_slots(), true ) ) ) {
					continue;
				}
				$entry['slot'] = $slot;
				$out[ $file ]  = $entry;
			}
		}
		return $out;
	}

	/**
	 * What the connected instances offer for the installed themes: folder => entry with the slot
	 * it comes from. A theme an instance delivered is only ever taken from that instance; for the
	 * others the primary instance comes first.
	 *
	 * @return array<string,array>
	 */
	public static function theme_offers() {
		$out = array();
		foreach ( LHC_State::paired_slots( true ) as $slot ) {
			$catalog = LHC_State::in_slot(
				$slot,
				function () {
					return self::catalog()['themes'];
				}
			);
			foreach ( $catalog as $stylesheet => $entry ) {
				$owner = LHC_State::owner( LHC_Installer::theme_key( $stylesheet ) );
				if ( isset( $out[ $stylesheet ] ) || ( $owner && $owner !== $slot && in_array( $owner, LHC_State::paired_slots(), true ) ) ) {
					continue;
				}
				$entry['slot']      = $slot;
				$out[ $stylesheet ] = $entry;
			}
		}
		return $out;
	}

	/**
	 * Refreshes an old catalog when WordPress checks for updates.
	 *
	 * @param mixed $transient Update data being stored.
	 * @return mixed
	 */
	public static function on_check( $transient ) {
		if ( self::enabled() ) {
			foreach ( LHC_State::paired_slots( true ) as $slot ) {
				LHC_State::in_slot(
					$slot,
					function () {
						if ( self::catalog()['fetched'] < time() - self::MAX_AGE ) {
							self::refresh();
						}
					}
				);
			}
		}
		// Entries of Lighthouse are only added when the data is read, never stored, so switching
		// the display off or a changed catalog takes effect at once.
		if ( is_object( $transient ) ) {
			foreach ( array( 'response', 'no_update' ) as $list ) {
				if ( isset( $transient->$list ) && is_array( $transient->$list ) ) {
					foreach ( $transient->$list as $file => $item ) {
						if ( is_object( $item ) && isset( $item->id ) && 0 === strpos( (string) $item->id, 'lighthouse/' ) ) {
							unset( $transient->{$list}[ $file ] );
						}
					}
				}
			}
		}
		return $transient;
	}

	/**
	 * Puts the repository versions into the update data WordPress reads.
	 *
	 * @param mixed $transient Update data.
	 * @return mixed
	 */
	public static function inject( $transient ) {
		if ( ! is_object( $transient ) || ! self::enabled() ) {
			return $transient;
		}
		$catalog = self::offers();
		if ( ! $catalog ) {
			return $transient;
		}
		$installed = self::installed();
		if ( ! isset( $transient->response ) || ! is_array( $transient->response ) ) {
			$transient->response = array();
		}
		if ( ! isset( $transient->no_update ) || ! is_array( $transient->no_update ) ) {
			$transient->no_update = array();
		}
		foreach ( $catalog as $file => $entry ) {
			if ( ! isset( $installed[ $file ] ) || $installed[ $file ]['slug'] !== $entry['slug'] ) {
				continue;
			}
			$item = (object) array(
				'id'           => 'lighthouse/' . $entry['slug'],
				'slug'         => $entry['slug'],
				'plugin'       => $file,
				'new_version'  => $entry['version'],
				'url'          => '',
				'package'      => self::SCHEME . rawurlencode( $entry['slug'] ) . '/' . rawurlencode( $entry['version'] ),
				'requires'     => $entry['requires'],
				'requires_php' => $entry['requires_php'],
				'icons'        => array(),
				'banners'      => array(),
				'tested'       => '',
			);
			unset( $transient->response[ $file ], $transient->no_update[ $file ] );
			if ( version_compare( $entry['version'], $installed[ $file ]['version'], '>' ) ) {
				$transient->response[ $file ] = $item;
			} else {
				$transient->no_update[ $file ] = $item;
			}
		}
		return $transient;
	}

	/**
	 * Keeps entries of Lighthouse out of the stored theme updates; they are added when read.
	 *
	 * @param mixed $transient Update data being stored.
	 * @return mixed
	 */
	public static function on_check_themes( $transient ) {
		if ( is_object( $transient ) ) {
			foreach ( array( 'response', 'no_update' ) as $list ) {
				if ( isset( $transient->$list ) && is_array( $transient->$list ) ) {
					foreach ( $transient->$list as $stylesheet => $item ) {
						if ( is_array( $item ) && isset( $item['package'] ) && 0 === strpos( (string) $item['package'], self::SCHEME ) ) {
							unset( $transient->{$list}[ $stylesheet ] );
						}
					}
				}
			}
		}
		return $transient;
	}

	/**
	 * The theme updates WordPress reads: offers of WordPress.org for themes a paired instance
	 * delivered are held back, and the repository versions are put in.
	 *
	 * @param mixed $transient Update data of the themes.
	 * @return mixed
	 */
	public static function themes( $transient ) {
		$transient = self::hold_themes( $transient );
		if ( ! is_object( $transient ) || ! self::enabled() ) {
			return $transient;
		}
		$offers = self::theme_offers();
		if ( ! $offers ) {
			return $transient;
		}
		$installed = self::installed_themes();
		if ( ! isset( $transient->response ) || ! is_array( $transient->response ) ) {
			$transient->response = array();
		}
		if ( ! isset( $transient->no_update ) || ! is_array( $transient->no_update ) ) {
			$transient->no_update = array();
		}
		foreach ( $offers as $stylesheet => $entry ) {
			if ( ! isset( $installed[ $stylesheet ] ) ) {
				continue;
			}
			$item = array(
				'theme'        => $stylesheet,
				'new_version'  => $entry['version'],
				'url'          => '',
				'package'      => self::SCHEME . 'theme/' . rawurlencode( $stylesheet ) . '/' . rawurlencode( $entry['version'] ),
				'requires'     => $entry['requires'],
				'requires_php' => $entry['requires_php'],
			);
			unset( $transient->response[ $stylesheet ], $transient->no_update[ $stylesheet ] );
			if ( version_compare( $entry['version'], $installed[ $stylesheet ], '>' ) ) {
				$transient->response[ $stylesheet ] = $item;
			} else {
				$transient->no_update[ $stylesheet ] = $item;
			}
		}
		return $transient;
	}

	/**
	 * Keeps WordPress from offering a theme of the same name from WordPress.org in place of a
	 * theme that a paired Lighthouse instance delivered; that theme is updated from there.
	 *
	 * @param mixed $transient Update data of the themes.
	 * @return mixed
	 */
	public static function hold_themes( $transient ) {
		if ( ! is_object( $transient ) || empty( $transient->response ) || ! is_array( $transient->response ) ) {
			return $transient;
		}
		$paired = LHC_State::paired_slots();
		foreach ( array_keys( $transient->response ) as $slug ) {
			$owner = LHC_State::owner( LHC_Installer::theme_key( (string) $slug ) );
			if ( $owner && in_array( $owner, $paired, true ) ) {
				unset( $transient->response[ $slug ] );
			}
		}
		return $transient;
	}

	/**
	 * Loads a repository package when WordPress starts an update of such a plugin.
	 *
	 * @param mixed  $reply   Earlier result of the filter.
	 * @param string $package Package address from the update data.
	 * @return mixed Path of the checked package, a WP_Error or the unchanged reply.
	 */
	public static function pre_download( $reply, $package ) {
		if ( ! is_string( $package ) || 0 !== strpos( $package, self::SCHEME ) ) {
			return $reply;
		}
		if ( ! self::enabled() ) {
			return new WP_Error( 'lhc_off', __( 'Updates from Lighthouse are switched off on this site.', 'lighthouse-connector' ) );
		}
		$parts = explode( '/', substr( $package, strlen( self::SCHEME ) ) );
		$theme = 3 === count( $parts ) && 'theme' === $parts[0];
		if ( $theme ) {
			array_shift( $parts );
		}
		if ( 2 !== count( $parts ) ) {
			return new WP_Error( 'lhc_package', __( 'The package details are invalid.', 'lighthouse-connector' ) );
		}
		$slug    = rawurldecode( $parts[0] );
		$version = rawurldecode( $parts[1] );
		// The package comes from the instance that offers this plugin or theme for the site,
		// whoever started the update: the site asks that instance itself, with its own key for it.
		$source = 0;
		foreach ( $theme ? self::theme_offers() : self::offers() as $entry ) {
			if ( $entry['slug'] === $slug && $entry['version'] === $version ) {
				$source = (int) $entry['slot'];
				break;
			}
		}
		if ( ! $source ) {
			return new WP_Error( 'lhc_package', __( 'No connected Lighthouse instance offers this package.', 'lighthouse-connector' ) );
		}
		$asking = LHC_State::slot();
		return LHC_State::in_slot(
			$source,
			function () use ( $slug, $version, $asking, $source, $theme ) {
				$answer = self::request(
					'package',
					array(
						'slug'    => $slug,
						'version' => $version,
						'kind'    => $theme ? 'theme' : 'plugin',
					)
				);
				if ( is_wp_error( $answer ) ) {
					return new WP_Error( 'lhc_package', sprintf( __( 'Lighthouse did not provide the package: %s', 'lighthouse-connector' ), $answer->get_error_message() ) );
				}
				if ( ! isset( $answer['slug'], $answer['version'] ) || $answer['slug'] !== $slug || $answer['version'] !== $version ) {
					return new WP_Error( 'lhc_package', __( 'Lighthouse delivered a different package.', 'lighthouse-connector' ) );
				}
				$tmp = LHC_Installer::fetch_verified( $answer, $theme ? 'theme' : 'plugin' );
				if ( is_wp_error( $tmp ) ) {
					return $tmp;
				}
				LHC_State::set_owner( $theme ? LHC_Installer::theme_key( $slug ) : $slug );
				if ( $theme ) {
					/* translators: 1: theme folder, 2: version */
					$by = __( '%1$s %2$s loaded from Lighthouse, through the theme updates', 'lighthouse-connector' );
				} else {
					$by = LHC_Rest::running() ? ( $asking === $source ? __( '%1$s %2$s loaded from Lighthouse, on command from Lighthouse', 'lighthouse-connector' ) : __( '%1$s %2$s loaded from Lighthouse, triggered by another instance', 'lighthouse-connector' ) ) : __( '%1$s %2$s loaded from Lighthouse, through the plugin list', 'lighthouse-connector' );
				}
				LHC_State::log( $theme ? 'theme.update' : 'plugin.update', LHC_Rest::running() ? '' : wp_get_current_user()->user_login, true, sprintf( $by, $slug, $version ) );
				return $tmp;
			}
		);
	}

	/**
	 * Details of a repository plugin for the "View details" window.
	 *
	 * @param mixed  $result Earlier result.
	 * @param string $action Requested action.
	 * @param object $args   Arguments.
	 * @return mixed
	 */
	public static function info( $result, $action, $args ) {
		if ( 'plugin_information' !== $action || ! self::enabled() || ! is_object( $args ) || empty( $args->slug ) ) {
			return $result;
		}
		foreach ( self::offers() as $entry ) {
			if ( $entry['slug'] !== $args->slug ) {
				continue;
			}
			return (object) array(
				'name'          => $entry['name'],
				'slug'          => $entry['slug'],
				'version'       => $entry['version'],
				'author'        => esc_html( $entry['author'] ),
				'requires'      => $entry['requires'],
				'requires_php'  => $entry['requires_php'],
				'sections'      => array(
					'description' => '' !== $entry['description'] ? wpautop( esc_html( $entry['description'] ) ) : __( '<p>Plugin from the Lighthouse repository.</p>', 'lighthouse-connector' ),
					'changelog'   => '' !== $entry['changelog'] ? wpautop( esc_html( $entry['changelog'] ) ) : __( '<p>No details.</p>', 'lighthouse-connector' ),
				),
				'download_link' => '',
			);
		}
		return $result;
	}

	/**
	 * Sends a signed request to Lighthouse and checks the signed answer.
	 *
	 * @param string $type Message type, also the route.
	 * @param array  $data Payload.
	 * @return array|WP_Error
	 */
	private static function request( $type, array $data ) {
		$body     = wp_json_encode(
			array(
				'v'     => LHC_PROTOCOL,
				'site'  => (string) LHC_State::value( 'site_id' ),
				'type'  => $type,
				'iat'   => time(),
				'nonce' => LHC_Crypto::token( 16 ),
				'data'  => $data,
			)
		);
		$response = wp_remote_post(
			untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/' . $type,
			array(
				'timeout' => 15,
				'headers' => array(
					'Content-Type'      => 'application/json',
					LHC_Rest::SIGNATURE => LHC_Crypto::sign( $body ),
				),
				'body'    => $body,
			)
		);
		if ( is_wp_error( $response ) ) {
			return new WP_Error( 'lhc_unreachable', __( 'Lighthouse is not reachable.', 'lighthouse-connector' ) );
		}
		$raw  = (string) wp_remote_retrieve_body( $response );
		$code = (int) wp_remote_retrieve_response_code( $response );
		if ( 200 !== $code ) {
			$error = json_decode( $raw, true );
			$text  = is_array( $error ) && isset( $error['error']['message'] ) ? sanitize_text_field( (string) $error['error']['message'] ) : 'abgelehnt';
			return new WP_Error( 'lhc_rejected', $text );
		}
		if ( ! LHC_Crypto::verify( $raw, (string) wp_remote_retrieve_header( $response, LHC_Rest::SIGNATURE ), (string) LHC_State::value( 'instance_key' ) ) ) {
			return new WP_Error( 'lhc_signature', __( 'The answer is not signed by Lighthouse.', 'lighthouse-connector' ) );
		}
		$answer = json_decode( $raw, true );
		if ( ! is_array( $answer ) || (string) ( isset( $answer['site'] ) ? $answer['site'] : '' ) !== (string) LHC_State::value( 'site_id' ) ) {
			return new WP_Error( 'lhc_answer', __( 'The answer from Lighthouse is invalid.', 'lighthouse-connector' ) );
		}
		return $answer;
	}
}
