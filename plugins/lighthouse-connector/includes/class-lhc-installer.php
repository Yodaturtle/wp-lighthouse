<?php
/**
 * Installing, updating and removing plugins with verification and rollback.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * All changes run through the WordPress upgrader. Before an existing plugin is
 * replaced, its folder is copied aside. After the change the site is requested
 * once through a loopback call; if that request does not answer, the copy is
 * put back. This check happens inside the same request in which the connector
 * is already loaded, so it still works when the new plugin version is broken.
 */
class LHC_Installer {

	const HEALTH_PARAM     = 'lhc_health';
	const HEALTH_TRANSIENT = 'lhc_health_token';
	const HEALTH_ANSWER    = 'LHC-HEALTH-OK';

	/**
	 * Backup that must be restored if the current request dies.
	 *
	 * @var array|null
	 */
	private static $pending_backup = null;

	/**
	 * Whether the plugin code loaded in this request no longer matches the active plugins.
	 *
	 * @var bool
	 */
	private static $stale = false;

	/**
	 * Whether a plugin was switched on or off in this request. The code of a plugin that was
	 * switched off stays loaded until the request ends, and so does the code of one whose
	 * activation failed. A plugin that defines the same functions or classes cannot be
	 * loaded next to it, so what follows belongs into a fresh request.
	 *
	 * @return bool
	 */
	public static function stale() {
		return self::$stale;
	}

	/**
	 * Registers the loopback health answer.
	 */
	public static function init() {
		add_action( 'wp_loaded', array( __CLASS__, 'answer_health_check' ), PHP_INT_MAX );
	}

	/**
	 * Answers the loopback request once WordPress and all plugins have loaded.
	 */
	public static function answer_health_check() {
		// phpcs:ignore WordPress.Security.NonceVerification.Recommended -- authenticated by a random one-time token.
		if ( empty( $_GET[ self::HEALTH_PARAM ] ) ) {
			return;
		}
		// phpcs:ignore WordPress.Security.NonceVerification.Recommended
		$given    = sanitize_text_field( wp_unslash( $_GET[ self::HEALTH_PARAM ] ) );
		$expected = get_transient( self::HEALTH_TRANSIENT );
		if ( $expected && hash_equals( (string) $expected, $given ) ) {
			nocache_headers();
			header( 'Content-Type: text/plain; charset=utf-8' );
			echo self::HEALTH_ANSWER; // phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- constant.
			exit;
		}
	}

	/**
	 * Loads the WordPress upgrade API and prepares direct filesystem access.
	 *
	 * @return true|WP_Error
	 */
	private static function prepare() {
		require_once ABSPATH . 'wp-admin/includes/file.php';
		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		require_once ABSPATH . 'wp-admin/includes/plugin-install.php';
		require_once ABSPATH . 'wp-admin/includes/class-wp-upgrader.php';
		require_once ABSPATH . 'wp-admin/includes/misc.php';
		require_once ABSPATH . 'wp-admin/includes/update.php';

		if ( 'direct' !== get_filesystem_method() ) {
			return new WP_Error( 'lhc_filesystem', __( 'WordPress cannot write to the file system directly on this site.', 'lighthouse-connector' ) );
		}
		if ( ! WP_Filesystem() ) {
			return new WP_Error( 'lhc_filesystem', __( 'The file system is not writable.', 'lighthouse-connector' ) );
		}
		if ( function_exists( 'set_time_limit' ) ) {
			@set_time_limit( 600 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may be disabled by the host.
		}
		ignore_user_abort( true );
		return true;
	}

	/**
	 * Finds the main file of an installed plugin by its slug.
	 *
	 * @param string $slug Plugin slug.
	 * @return string Plugin file relative to the plugins directory, or an empty string.
	 */
	public static function file_for_slug( $slug ) {
		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		wp_cache_delete( 'plugins', 'plugins' );
		foreach ( array_keys( get_plugins() ) as $file ) {
			if ( LHC_Inventory::slug_of( $file ) === $slug ) {
				return $file;
			}
		}
		return '';
	}

	/**
	 * Whether a plugin file belongs to this connector.
	 *
	 * @param string $file Plugin file.
	 * @return bool
	 */
	private static function is_self( $file ) {
		return plugin_basename( LHC_FILE ) === $file;
	}

	/**
	 * Installs or replaces a plugin from the Lighthouse repository.
	 *
	 * @param array $args Command arguments: slug, version, sha256, size, signature, download_url, activate.
	 * @return array|WP_Error Result with a message.
	 */
	public static function install_from_repository( array $args ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		// A plugin another instance delivered stays with that instance: only it sends packages for it.
		$wanted = isset( $args['slug'] ) && is_scalar( $args['slug'] ) ? (string) $args['slug'] : '';
		$owner  = LHC_State::owner( $wanted );
		if ( $owner && $owner !== LHC_State::slot() && self::file_for_slug( $wanted ) && dirname( plugin_basename( LHC_FILE ) ) !== $wanted
			&& in_array( $owner, LHC_State::paired_slots(), true ) ) {
			return new WP_Error( 'lhc_foreign', __( 'Another Lighthouse instance delivers this plugin on this site. An update can be triggered; the site fetches the package there.', 'lighthouse-connector' ) );
		}
		$tmp = self::fetch_verified( $args );
		if ( is_wp_error( $tmp ) ) {
			return $tmp;
		}
		$slug    = (string) $args['slug'];
		$version = (string) $args['version'];

		$existing   = self::file_for_slug( $slug );
		$was_active = $existing && is_plugin_active( $existing );
		$previous   = '';
		if ( $existing ) {
			$installed = get_plugins();
			$previous  = isset( $installed[ $existing ]['Version'] ) ? (string) $installed[ $existing ]['Version'] : '';
		}
		$backup = $existing ? self::backup( $slug ) : null;
		if ( is_wp_error( $backup ) ) {
			wp_delete_file( $tmp );
			return $backup;
		}

		// The archive must unpack into a folder named exactly like the slug.
		$check_source = static function ( $source ) use ( $slug ) {
			if ( is_wp_error( $source ) ) {
				return $source;
			}
			if ( basename( untrailingslashit( $source ) ) !== $slug ) {
				return new WP_Error( 'lhc_folder', __( 'The main folder of the package does not match the plugin.', 'lighthouse-connector' ) );
			}
			return $source;
		};
		add_filter( 'upgrader_source_selection', $check_source, 1 );

		$skin     = new WP_Ajax_Upgrader_Skin();
		$upgrader = new Plugin_Upgrader( $skin );
		if ( $was_active ) {
			$upgrader->maintenance_mode( true );
		}
		$result = $upgrader->install( $tmp, array( 'overwrite_package' => true ) );
		if ( $was_active ) {
			$upgrader->maintenance_mode( false );
		}
		remove_filter( 'upgrader_source_selection', $check_source, 1 );
		wp_delete_file( $tmp );

		$error = self::upgrade_error( $result, $skin );
		if ( $error ) {
			return new WP_Error( 'lhc_install', $error . self::restore_note( $backup ) );
		}

		$file = self::file_for_slug( $slug );
		if ( ! $file ) {
			return new WP_Error( 'lhc_install', __( 'The plugin was not found after the installation.', 'lighthouse-connector' ) . self::restore_note( $backup ) );
		}
		LHC_State::set_owner( $slug );

		$note = '';
		if ( $was_active ) {
			$health = self::health_check();
			if ( false === $health ) {
				return new WP_Error( 'lhc_rolled_back', sprintf( __( 'The site stopped answering after the update to %s.', 'lighthouse-connector' ), $version ) . self::restore_note( $backup ) );
			}
			if ( null === $health ) {
				$note = ' ' . __( 'The site could not check itself.', 'lighthouse-connector' );
			}
		}

		$activated = false;
		if ( ! empty( $args['activate'] ) && ! is_plugin_active( $file ) ) {
			$activation = self::activate( $file );
			if ( is_wp_error( $activation ) ) {
				self::discard( $backup );
				return new WP_Error( 'lhc_activate', sprintf( __( 'Version %1$s was installed, but activation failed: %2$s', 'lighthouse-connector' ), $version, $activation->get_error_message() ) );
			}
			$activated = true;
		}
		self::discard( $backup );

		// The message says what happened: a new plugin, another version, or the same one again.
		if ( $existing && '' !== $previous && $previous !== $version ) {
			$text = $activated ? __( 'Updated from %1$s to %2$s and activated.', 'lighthouse-connector' ) : __( 'Updated from %1$s to %2$s.', 'lighthouse-connector' );
			return array( 'message' => sprintf( $text, $previous, $version ) . $note );
		}
		if ( $existing ) {
			$text = $activated ? __( 'Version %s installed again and activated.', 'lighthouse-connector' ) : __( 'Version %s installed again.', 'lighthouse-connector' );
		} else {
			$text = $activated ? __( 'Version %s installed and activated.', 'lighthouse-connector' ) : __( 'Version %s installed.', 'lighthouse-connector' );
		}
		return array( 'message' => sprintf( $text, $version ) . $note );
	}

	/**
	 * Downloads a package of the paired Lighthouse instance and checks size, hash and the
	 * signature of the instance key.
	 *
	 * @param array $args slug, version, sha256, size, signature and download_url.
	 * @return string|WP_Error Path of the checked temporary file.
	 */
	public static function fetch_verified( array $args, $kind = 'plugin' ) {
		foreach ( array( 'slug', 'version', 'sha256', 'size', 'signature', 'download_url' ) as $key ) {
			if ( empty( $args[ $key ] ) || ! is_scalar( $args[ $key ] ) ) {
				return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
			}
		}
		$slug    = (string) $args['slug'];
		$version = (string) $args['version'];
		if ( ! preg_match( '/^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$/', $slug ) ) {
			return new WP_Error( 'lhc_args', __( 'The plugin slug is invalid.', 'lighthouse-connector' ) );
		}

		// Packages are only ever fetched from the paired Lighthouse instance.
		$base = untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/download/';
		if ( 0 !== strpos( (string) $args['download_url'], $base ) ) {
			return new WP_Error( 'lhc_source', __( 'The package source does not belong to the paired Lighthouse instance.', 'lighthouse-connector' ) );
		}

		$tmp = wp_tempnam( $slug . '.zip' );
		if ( ! $tmp ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		$response = wp_remote_get(
			(string) $args['download_url'],
			array(
				'timeout'  => 300,
				'stream'   => true,
				'filename' => $tmp,
			)
		);
		if ( is_wp_error( $response ) || 200 !== (int) wp_remote_retrieve_response_code( $response ) ) {
			wp_delete_file( $tmp );
			return new WP_Error( 'lhc_download', __( 'The package could not be loaded from Lighthouse.', 'lighthouse-connector' ) );
		}

		// Integrity and origin: size, hash and the signature of the instance key must all match.
		$size     = (int) filesize( $tmp );
		$sha256   = hash_file( 'sha256', $tmp );
		$manifest = 'theme' === $kind ? LHC_Crypto::theme_manifest( $slug, $version, $sha256, $size ) : LHC_Crypto::package_manifest( $slug, $version, $sha256, $size );
		$signed   = LHC_Crypto::verify(
			$manifest,
			(string) $args['signature'],
			(string) LHC_State::value( 'instance_key' )
		);
		if ( (int) $args['size'] !== $size || ! hash_equals( strtolower( (string) $args['sha256'] ), $sha256 ) || ! $signed ) {
			wp_delete_file( $tmp );
			return new WP_Error( 'lhc_signature', __( 'The signature of the package is invalid. Nothing was installed.', 'lighthouse-connector' ) );
		}
		return $tmp;
	}

	/**
	 * Installs a plugin from WordPress.org.
	 *
	 * @param array $args Command arguments: slug, activate and, to install one version instead of
	 *                    the current one, version.
	 * @return array|WP_Error
	 */
	public static function install_from_wporg( array $args ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		$slug = isset( $args['slug'] ) ? sanitize_key( $args['slug'] ) : '';
		if ( '' === $slug ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		if ( self::file_for_slug( $slug ) ) {
			return new WP_Error( 'lhc_exists', __( 'The plugin is already installed.', 'lighthouse-connector' ) );
		}
		$version = isset( $args['version'] ) ? preg_replace( '/[^0-9A-Za-z.+\-]/', '', (string) $args['version'] ) : '';
		$api     = plugins_api(
			'plugin_information',
			array(
				'slug'   => $slug,
				'fields' => array(
					'sections' => false,
					'versions' => '' !== $version,
				),
			)
		);
		if ( is_wp_error( $api ) || empty( $api->download_link ) ) {
			return new WP_Error( 'lhc_wporg', __( 'The plugin was not found on WordPress.org.', 'lighthouse-connector' ) );
		}
		$link      = $api->download_link;
		$installed = isset( $api->version ) ? (string) $api->version : '';
		if ( '' !== $version ) {
			// The directory lists the address of every version it still offers.
			$versions = isset( $api->versions ) ? (array) $api->versions : array();
			if ( empty( $versions[ $version ] ) ) {
				/* translators: %s: version number */
				return new WP_Error( 'lhc_wporg', sprintf( __( 'WordPress.org does not offer version %s of the plugin.', 'lighthouse-connector' ), $version ) );
			}
			$link      = (string) $versions[ $version ];
			$installed = $version;
		}
		$skin     = new WP_Ajax_Upgrader_Skin();
		$upgrader = new Plugin_Upgrader( $skin );
		$result   = $upgrader->install( $link );
		$error    = self::upgrade_error( $result, $skin );
		if ( $error ) {
			return new WP_Error( 'lhc_install', $error );
		}
		$file = self::file_for_slug( $slug );
		if ( ! $file ) {
			return new WP_Error( 'lhc_install', __( 'The plugin was not found after the installation.', 'lighthouse-connector' ) );
		}
		$activated = false;
		if ( ! empty( $args['activate'] ) ) {
			$activation = self::activate( $file );
			if ( is_wp_error( $activation ) ) {
				return new WP_Error( 'lhc_activate', sprintf( __( 'Installed, but activation failed: %s', 'lighthouse-connector' ), $activation->get_error_message() ) );
			}
			$activated = true;
		}
		return array( 'message' => sprintf( $activated ? __( 'Version %s installed and activated.', 'lighthouse-connector' ) : __( 'Version %s installed.', 'lighthouse-connector' ), $installed ) );
	}

	/**
	 * Updates a plugin through its regular update source (WordPress.org or the vendor).
	 *
	 * @param array $args Command arguments: file.
	 * @return array|WP_Error
	 */
	public static function update( array $args ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		$file = isset( $args['file'] ) ? (string) $args['file'] : '';
		$all  = get_plugins();
		if ( '' === $file || ! isset( $all[ $file ] ) ) {
			return new WP_Error( 'lhc_missing', __( 'The plugin is not installed.', 'lighthouse-connector' ) );
		}
		wp_update_plugins();
		$updates = get_site_transient( 'update_plugins' );
		if ( empty( $updates->response[ $file ] ) ) {
			return array( 'message' => __( 'The plugin is already up to date.', 'lighthouse-connector' ) );
		}
		$old_version = $all[ $file ]['Version'];
		$was_active  = is_plugin_active( $file );
		$slug        = LHC_Inventory::slug_of( $file );
		$backup      = ( '.' !== dirname( $file ) ) ? self::backup( $slug ) : null;
		if ( is_wp_error( $backup ) ) {
			return $backup;
		}

		$skin     = new WP_Ajax_Upgrader_Skin();
		$upgrader = new Plugin_Upgrader( $skin );
		$results  = $upgrader->bulk_upgrade( array( $file ) );
		$result   = is_array( $results ) && array_key_exists( $file, $results ) ? $results[ $file ] : $results;
		$error    = self::upgrade_error( $result, $skin );
		if ( $error ) {
			return new WP_Error( 'lhc_update', $error . self::restore_note( $backup ) );
		}

		wp_cache_delete( 'plugins', 'plugins' );
		$now         = get_plugins();
		$new_version = isset( $now[ $file ] ) ? $now[ $file ]['Version'] : '';
		$note        = '';
		if ( $was_active ) {
			$health = self::health_check();
			if ( false === $health ) {
				return new WP_Error( 'lhc_rolled_back', sprintf( __( 'The site stopped answering after the update from %1$s to %2$s.', 'lighthouse-connector' ), $old_version, $new_version ) . self::restore_note( $backup ) );
			}
			if ( null === $health ) {
				$note = ' ' . __( 'The site could not check itself.', 'lighthouse-connector' );
			}
		}
		self::discard( $backup );
		return array( 'message' => sprintf( __( 'Updated from %1$s to %2$s.', 'lighthouse-connector' ), $old_version, $new_version ) . $note );
	}

	/**
	 * Updates a theme through its regular update source.
	 *
	 * @param array $args Command arguments: slug.
	 * @return array|WP_Error
	 */
	public static function update_theme( array $args ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		$slug  = isset( $args['slug'] ) ? (string) $args['slug'] : '';
		$theme = wp_get_theme( $slug );
		if ( '' === $slug || ! $theme->exists() ) {
			return new WP_Error( 'lhc_missing', __( 'The theme is not installed.', 'lighthouse-connector' ) );
		}
		wp_update_themes();
		$updates = get_site_transient( 'update_themes' );
		if ( empty( $updates->response[ $slug ] ) ) {
			return array( 'message' => __( 'The theme is already up to date.', 'lighthouse-connector' ) );
		}
		$old_version = $theme->get( 'Version' );
		$skin        = new WP_Ajax_Upgrader_Skin();
		$upgrader    = new Theme_Upgrader( $skin );
		$results     = $upgrader->bulk_upgrade( array( $slug ) );
		$result      = is_array( $results ) && array_key_exists( $slug, $results ) ? $results[ $slug ] : $results;
		$error       = self::upgrade_error( $result, $skin );
		if ( $error ) {
			return new WP_Error( 'lhc_update', $error );
		}
		wp_clean_themes_cache();
		return array( 'message' => sprintf( __( 'Updated from %1$s to %2$s.', 'lighthouse-connector' ), $old_version, wp_get_theme( $slug )->get( 'Version' ) ) );
	}

	/**
	 * Installs a theme from WordPress.org. The theme is not switched on unless asked for.
	 *
	 * @param array $args Command arguments: slug, activate.
	 * @return array|WP_Error
	 */
	public static function install_theme( array $args ) {
		if ( 'repo' === ( isset( $args['source'] ) ? $args['source'] : '' ) ) {
			return self::install_theme_from_repository( $args );
		}
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		require_once ABSPATH . 'wp-admin/includes/theme.php';
		$slug = isset( $args['slug'] ) ? sanitize_key( $args['slug'] ) : '';
		if ( '' === $slug ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		if ( wp_get_theme( $slug )->exists() ) {
			return new WP_Error( 'lhc_exists', __( 'The theme is already installed.', 'lighthouse-connector' ) );
		}
		$api = themes_api(
			'theme_information',
			array(
				'slug'   => $slug,
				'fields' => array( 'sections' => false ),
			)
		);
		if ( is_wp_error( $api ) || empty( $api->download_link ) ) {
			return new WP_Error( 'lhc_wporg', __( 'The theme was not found on WordPress.org.', 'lighthouse-connector' ) );
		}
		$skin     = new WP_Ajax_Upgrader_Skin();
		$upgrader = new Theme_Upgrader( $skin );
		$result   = $upgrader->install( $api->download_link );
		$error    = self::upgrade_error( $result, $skin );
		if ( $error ) {
			return new WP_Error( 'lhc_install', $error );
		}
		wp_clean_themes_cache();
		if ( ! wp_get_theme( $slug )->exists() ) {
			return new WP_Error( 'lhc_install', __( 'The theme was not found after the installation.', 'lighthouse-connector' ) );
		}
		$activated = false;
		if ( ! empty( $args['activate'] ) ) {
			$activation = self::activate_theme( array( 'slug' => $slug ) );
			if ( is_wp_error( $activation ) ) {
				return new WP_Error( 'lhc_activate', sprintf( __( 'Installed, but activation failed: %s', 'lighthouse-connector' ), $activation->get_error_message() ) );
			}
			$activated = true;
		}
		return array( 'message' => sprintf( $activated ? __( 'Version %s installed and activated.', 'lighthouse-connector' ) : __( 'Version %s installed.', 'lighthouse-connector' ), wp_get_theme( $slug )->get( 'Version' ) ) );
	}

	/**
	 * Key under which the instance that delivered a theme is recorded. Plugin slugs never
	 * contain a colon, so the two never meet.
	 *
	 * @param string $slug Theme folder.
	 * @return string
	 */
	public static function theme_key( $slug ) {
		return 'theme:' . $slug;
	}

	/**
	 * Installs or replaces a theme with a signed package of the paired Lighthouse instance.
	 * The theme is not switched on; when it is the active theme, the site is checked afterwards
	 * and the previous version comes back if it stopped answering.
	 *
	 * @param array $args Command arguments: slug, version, sha256, size, signature, download_url.
	 * @return array|WP_Error
	 */
	public static function install_theme_from_repository( array $args ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		require_once ABSPATH . 'wp-admin/includes/theme.php';
		$slug = isset( $args['slug'] ) && is_scalar( $args['slug'] ) ? (string) $args['slug'] : '';
		// A theme another instance delivered stays with that instance.
		$owner = LHC_State::owner( self::theme_key( $slug ) );
		if ( '' !== $slug && $owner && $owner !== LHC_State::slot() && wp_get_theme( $slug )->exists() && in_array( $owner, LHC_State::paired_slots(), true ) ) {
			return new WP_Error( 'lhc_foreign', __( 'Another Lighthouse instance delivers this theme on this site.', 'lighthouse-connector' ) );
		}
		$tmp = self::fetch_verified( $args, 'theme' );
		if ( is_wp_error( $tmp ) ) {
			return $tmp;
		}
		$version  = (string) $args['version'];
		$current  = wp_get_theme( $slug );
		$existing = $current->exists();
		$previous = $existing ? (string) $current->get( 'Version' ) : '';
		$active   = $existing && ( get_stylesheet() === $slug || get_template() === $slug );
		$backup   = $existing ? self::backup( $slug, get_theme_root( $slug ) ) : null;
		if ( is_wp_error( $backup ) ) {
			wp_delete_file( $tmp );
			return $backup;
		}

		// The archive must unpack into a folder named exactly like the theme.
		$check_source = static function ( $source ) use ( $slug ) {
			if ( is_wp_error( $source ) ) {
				return $source;
			}
			if ( basename( untrailingslashit( $source ) ) !== $slug ) {
				return new WP_Error( 'lhc_folder', __( 'The main folder of the package does not match the theme.', 'lighthouse-connector' ) );
			}
			return $source;
		};
		add_filter( 'upgrader_source_selection', $check_source, 1 );
		$skin     = new WP_Ajax_Upgrader_Skin();
		$upgrader = new Theme_Upgrader( $skin );
		if ( $active ) {
			$upgrader->maintenance_mode( true );
		}
		$result = $upgrader->install( $tmp, array( 'overwrite_package' => true ) );
		if ( $active ) {
			$upgrader->maintenance_mode( false );
		}
		remove_filter( 'upgrader_source_selection', $check_source, 1 );
		wp_delete_file( $tmp );
		wp_clean_themes_cache();

		$error = self::upgrade_error( $result, $skin );
		if ( $error ) {
			return new WP_Error( 'lhc_install', $error . self::restore_note( $backup ) );
		}
		if ( ! wp_get_theme( $slug )->exists() ) {
			return new WP_Error( 'lhc_install', __( 'The theme was not found after the installation.', 'lighthouse-connector' ) . self::restore_note( $backup ) );
		}
		LHC_State::set_owner( self::theme_key( $slug ) );

		$note = '';
		if ( $active ) {
			$health = self::health_check();
			if ( false === $health ) {
				return new WP_Error( 'lhc_rolled_back', sprintf( __( 'The site stopped answering after the update to %s.', 'lighthouse-connector' ), $version ) . self::restore_note( $backup ) );
			}
			if ( null === $health ) {
				$note = ' ' . __( 'The site could not check itself.', 'lighthouse-connector' );
			}
		}
		self::discard( $backup );

		if ( $existing && '' !== $previous && $previous !== $version ) {
			return array( 'message' => sprintf( __( 'Updated from %1$s to %2$s.', 'lighthouse-connector' ), $previous, $version ) . $note );
		}
		$text = $existing ? __( 'Version %s installed again.', 'lighthouse-connector' ) : __( 'Version %s installed.', 'lighthouse-connector' );
		return array( 'message' => sprintf( $text, $version ) . $note );
	}

	/**
	 * Makes an installed theme the theme of the site.
	 *
	 * @param array $args Command arguments: slug.
	 * @return array|WP_Error
	 */
	public static function activate_theme( array $args ) {
		require_once ABSPATH . 'wp-admin/includes/theme.php';
		$slug  = isset( $args['slug'] ) ? (string) $args['slug'] : '';
		$theme = wp_get_theme( $slug );
		if ( '' === $slug || ! $theme->exists() ) {
			return new WP_Error( 'lhc_missing', __( 'The theme is not installed.', 'lighthouse-connector' ) );
		}
		if ( get_stylesheet() === $slug ) {
			return new WP_Error( 'lhc_state', __( 'The theme is active already.', 'lighthouse-connector' ) );
		}
		// A broken theme, a child without its parent, or one that asks for a newer WordPress or PHP.
		$errors = $theme->errors();
		if ( is_wp_error( $errors ) ) {
			return new WP_Error( 'lhc_theme', sprintf( __( 'The theme cannot be used: %s', 'lighthouse-connector' ), wp_strip_all_tags( $errors->get_error_message() ) ) );
		}
		if ( function_exists( 'validate_theme_requirements' ) ) {
			$fits = validate_theme_requirements( $slug );
			if ( is_wp_error( $fits ) ) {
				return new WP_Error( 'lhc_theme', sprintf( __( 'The theme cannot be used: %s', 'lighthouse-connector' ), wp_strip_all_tags( $fits->get_error_message() ) ) );
			}
		}
		// The code of the theme that was active stays loaded until the request ends.
		self::$stale = true;
		switch_theme( $slug );
		if ( get_stylesheet() !== $slug ) {
			return new WP_Error( 'lhc_theme', __( 'The theme could not be activated.', 'lighthouse-connector' ) );
		}
		return array( 'message' => __( 'Theme activated.', 'lighthouse-connector' ) );
	}

	/**
	 * Deletes an installed theme. The active theme and its parent stay.
	 *
	 * @param array $args Command arguments: slug.
	 * @return array|WP_Error
	 */
	public static function delete_theme( array $args ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		require_once ABSPATH . 'wp-admin/includes/theme.php';
		$slug = isset( $args['slug'] ) ? (string) $args['slug'] : '';
		if ( '' === $slug || ! wp_get_theme( $slug )->exists() ) {
			return new WP_Error( 'lhc_missing', __( 'The theme is not installed.', 'lighthouse-connector' ) );
		}
		if ( get_stylesheet() === $slug ) {
			return new WP_Error( 'lhc_state', __( 'The active theme cannot be deleted.', 'lighthouse-connector' ) );
		}
		if ( get_template() === $slug ) {
			return new WP_Error( 'lhc_state', __( 'The theme is the parent of the active theme and cannot be deleted.', 'lighthouse-connector' ) );
		}
		$result = delete_theme( $slug );
		if ( is_wp_error( $result ) ) {
			return $result;
		}
		if ( ! $result || wp_get_theme( $slug )->exists() ) {
			return new WP_Error( 'lhc_delete', __( 'The theme could not be deleted.', 'lighthouse-connector' ) );
		}
		LHC_State::set_owner( self::theme_key( $slug ), false );
		wp_clean_themes_cache();
		return array( 'message' => __( 'Theme deleted.', 'lighthouse-connector' ) );
	}

	/**
	 * Installs pending translation updates.
	 *
	 * @return array|WP_Error
	 */
	public static function update_translations() {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		// Installing the language pack of WordPress can reveal further packs for plugins
		// and themes, so the check is repeated a few times until nothing is pending.
		$total     = 0;
		$installed = array();
		for ( $round = 0; $round < 3; $round++ ) {
			$pending = wp_get_translation_updates();
			// A pack that is offered again with the same date after it was installed would only loop.
			$pending = array_values(
				array_filter(
					$pending,
					function ( $pack ) use ( $installed ) {
						return ! isset( $installed[ self::pack_key( $pack ) ] );
					}
				)
			);
			if ( ! $pending ) {
				break;
			}
			$skin     = new WP_Ajax_Upgrader_Skin();
			$upgrader = new Language_Pack_Upgrader( $skin );
			$result   = $upgrader->bulk_upgrade( $pending );
			if ( is_wp_error( $result ) ) {
				return new WP_Error( 'lhc_update', $result->get_error_message() );
			}
			if ( false === $result ) {
				return new WP_Error( 'lhc_update', __( 'The translations could not be updated.', 'lighthouse-connector' ) );
			}
			foreach ( $pending as $pack ) {
				$installed[ self::pack_key( $pack ) ] = isset( $pack->slug ) ? (string) $pack->slug : '';
			}
			$total += count( $pending );
			wp_clean_update_cache();
			wp_version_check();
			wp_update_plugins();
			wp_update_themes();
		}
		// WordPress.org may keep offering a pack it just delivered, when the date of the pack and that
		// of its files differ. That is named, so the offer that does not go away can be told apart.
		$again = array();
		foreach ( wp_get_translation_updates() as $pack ) {
			if ( isset( $installed[ self::pack_key( $pack ) ] ) ) {
				$again[] = $installed[ self::pack_key( $pack ) ];
			}
		}
		$note = $again ? ' ' . sprintf(
			/* translators: %s: list of the language packs offered again */
			__( 'WordPress.org still offers the same pack again: %s.', 'lighthouse-connector' ),
			implode( ', ', $again )
		) : '';
		if ( 0 === $total ) {
			return array( 'message' => __( 'All translations are up to date.', 'lighthouse-connector' ) );
		}
		/* translators: %d: number of updated translations */
		return array( 'message' => sprintf( _n( '%d translation updated.', '%d translations updated.', $total, 'lighthouse-connector' ), $total ) . $note );
	}

	/**
	 * What identifies an offered language pack, including its date.
	 *
	 * @param object $pack Pack as offered by WordPress.org.
	 * @return string
	 */
	private static function pack_key( $pack ) {
		$part = function ( $name ) use ( $pack ) {
			return isset( $pack->$name ) ? (string) $pack->$name : '';
		};
		return implode( '|', array( $part( 'type' ), $part( 'slug' ), $part( 'language' ), $part( 'updated' ) ) );
	}

	/**
	 * Updates WordPress itself to the version offered by WordPress.org.
	 * WordPress replaces its files, runs the database upgrade through its own
	 * loopback request and restores the previous files if the update fails.
	 *
	 * @return array|WP_Error
	 */
	public static function update_core() {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		if ( ! wp_is_file_mod_allowed( 'lighthouse_core_update' ) ) {
			return new WP_Error( 'lhc_update', __( 'File changes are locked on this site.', 'lighthouse-connector' ) );
		}
		wp_version_check( array(), true );
		$current = get_bloginfo( 'version' );
		$offer   = null;
		foreach ( (array) get_core_updates() as $candidate ) {
			if ( isset( $candidate->response, $candidate->current ) && 'upgrade' === $candidate->response && version_compare( $candidate->current, $current, '>' ) ) {
				$offer = $candidate;
				break;
			}
		}
		if ( ! $offer ) {
			return array( 'message' => __( 'WordPress is already up to date.', 'lighthouse-connector' ) );
		}
		$skin     = new WP_Ajax_Upgrader_Skin();
		$upgrader = new Core_Upgrader( $skin );
		$result   = $upgrader->upgrade( $offer );
		if ( is_wp_error( $result ) ) {
			return new WP_Error( 'lhc_update', sprintf( __( 'WordPress could not be updated: %s', 'lighthouse-connector' ), $result->get_error_message() ) );
		}
		$errors = $skin->get_errors();
		if ( is_wp_error( $errors ) && $errors->has_errors() ) {
			return new WP_Error( 'lhc_update', sprintf( __( 'WordPress could not be updated: %s', 'lighthouse-connector' ), $errors->get_error_message() ) );
		}
		$health = self::health_check();
		$note   = false === $health ? ' ' . __( 'WARNING: The site does not answer without errors after the update and must be checked.', 'lighthouse-connector' ) : '';
		return array(
			'message'     => sprintf( __( 'WordPress updated from %1$s to %2$s.', 'lighthouse-connector' ), $current, is_string( $result ) ? $result : $offer->current ) . $note,
			'new_version' => is_string( $result ) ? $result : $offer->current,
		);
	}

	/**
	 * Activates a plugin.
	 *
	 * @param string $file Plugin file.
	 * @return true|WP_Error
	 */
	public static function activate( $file ) {
		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		if ( ! array_key_exists( $file, get_plugins() ) ) {
			return new WP_Error( 'lhc_missing', __( 'The plugin is not installed.', 'lighthouse-connector' ) );
		}
		self::$stale = true;
		$result      = activate_plugin( $file );
		return is_wp_error( $result ) ? $result : true;
	}

	/**
	 * Deactivates a plugin.
	 *
	 * @param string $file Plugin file.
	 * @return true|WP_Error
	 */
	public static function deactivate( $file ) {
		require_once ABSPATH . 'wp-admin/includes/plugin.php';
		if ( self::is_self( $file ) ) {
			return new WP_Error( 'lhc_self', __( 'The connector cannot be deactivated remotely.', 'lighthouse-connector' ) );
		}
		if ( ! array_key_exists( $file, get_plugins() ) ) {
			return new WP_Error( 'lhc_missing', __( 'The plugin is not installed.', 'lighthouse-connector' ) );
		}
		if ( is_plugin_active( $file ) ) {
			self::$stale = true;
		}
		deactivate_plugins( $file );
		return true;
	}

	/**
	 * Deletes a plugin. An active plugin is deactivated first.
	 *
	 * @param string $file Plugin file.
	 * @return true|WP_Error
	 */
	public static function delete( $file ) {
		$ready = self::prepare();
		if ( is_wp_error( $ready ) ) {
			return $ready;
		}
		if ( self::is_self( $file ) ) {
			return new WP_Error( 'lhc_self', __( 'The connector cannot be deleted remotely.', 'lighthouse-connector' ) );
		}
		if ( ! array_key_exists( $file, get_plugins() ) ) {
			return new WP_Error( 'lhc_missing', __( 'The plugin is not installed.', 'lighthouse-connector' ) );
		}
		if ( is_plugin_active( $file ) ) {
			self::$stale = true;
			deactivate_plugins( $file );
		}
		$result = delete_plugins( array( $file ) );
		if ( is_wp_error( $result ) ) {
			return $result;
		}
		if ( $result ) {
			LHC_State::set_owner( LHC_Inventory::slug_of( $file ), false );
		}
		return $result ? true : new WP_Error( 'lhc_delete', __( 'The plugin could not be deleted.', 'lighthouse-connector' ) );
	}

	/**
	 * Extracts an error text from an upgrader run.
	 *
	 * @param mixed                 $result Upgrader result.
	 * @param WP_Ajax_Upgrader_Skin $skin   Skin that collected the errors.
	 * @return string Empty when the run succeeded.
	 */
	private static function upgrade_error( $result, $skin ) {
		if ( is_wp_error( $result ) ) {
			return $result->get_error_message();
		}
		if ( is_wp_error( $skin->result ) ) {
			return $skin->result->get_error_message();
		}
		$errors = $skin->get_errors();
		if ( is_wp_error( $errors ) && $errors->has_errors() ) {
			return $errors->get_error_message();
		}
		if ( true !== $result && ! is_array( $result ) ) {
			return __( 'The installation failed.', 'lighthouse-connector' );
		}
		return '';
	}

	// ---- backup and rollback -------------------------------------------------

	/**
	 * Copies the folder of a plugin aside.
	 *
	 * @param string $slug Plugin slug.
	 * @return array|WP_Error|null Backup descriptor, null when there is nothing to back up.
	 */
	private static function backup( $slug, $dir = '' ) {
		global $wp_filesystem;
		$source = trailingslashit( '' !== $dir ? $dir : WP_PLUGIN_DIR ) . $slug;
		if ( ! is_dir( $source ) ) {
			return null;
		}
		// Not inside wp-content/upgrade: the upgrader empties that folder before it unpacks a package.
		$root = trailingslashit( WP_CONTENT_DIR ) . 'upgrade-temp-backup/lighthouse';
		$dest = $root . '/' . $slug . '-' . time() . '-' . wp_generate_password( 6, false );
		if ( ! wp_mkdir_p( $dest ) ) {
			return new WP_Error( 'lhc_backup', __( 'The backup of the existing version could not be created.', 'lighthouse-connector' ) );
		}
		$copied = copy_dir( $source, $dest );
		if ( is_wp_error( $copied ) ) {
			$wp_filesystem->delete( $dest, true );
			return new WP_Error( 'lhc_backup', __( 'The existing version could not be backed up.', 'lighthouse-connector' ) );
		}
		$backup               = array(
			'slug'   => $slug,
			'source' => $source,
			'dest'   => $dest,
		);
		self::$pending_backup = $backup;
		return $backup;
	}

	/**
	 * Puts a backup back in place.
	 *
	 * @param array|null $backup Backup descriptor.
	 * @return bool Whether the previous version is in place again.
	 */
	public static function restore( $backup ) {
		global $wp_filesystem;
		self::$pending_backup = null;
		if ( ! is_array( $backup ) ) {
			return false;
		}
		if ( ! $wp_filesystem ) {
			require_once ABSPATH . 'wp-admin/includes/file.php';
			WP_Filesystem();
		}
		if ( ! $wp_filesystem || ! is_dir( $backup['dest'] ) || ! glob( trailingslashit( $backup['dest'] ) . '*' ) ) {
			return false;
		}
		$wp_filesystem->delete( $backup['source'], true );
		if ( ! wp_mkdir_p( $backup['source'] ) || is_wp_error( copy_dir( $backup['dest'], $backup['source'] ) ) ) {
			return false;
		}
		$wp_filesystem->delete( $backup['dest'], true );
		if ( function_exists( 'wp_opcache_invalidate_directory' ) ) {
			wp_opcache_invalidate_directory( $backup['source'] );
		}
		wp_clean_plugins_cache( true );
		wp_clean_themes_cache();
		return true;
	}

	/**
	 * Text that states truthfully whether the previous version is back.
	 *
	 * @param array|null $backup Backup descriptor.
	 * @return string
	 */
	private static function restore_note( $backup ) {
		if ( null === $backup ) {
			return '';
		}
		return self::restore( $backup )
			? ' ' . __( 'The previous version was restored.', 'lighthouse-connector' )
			: ' ' . __( 'WARNING: The previous version could not be restored. The site must be checked.', 'lighthouse-connector' );
	}

	/**
	 * Removes a backup that is no longer needed.
	 *
	 * @param array|null $backup Backup descriptor.
	 */
	private static function discard( $backup ) {
		global $wp_filesystem;
		if ( is_array( $backup ) && $wp_filesystem ) {
			$wp_filesystem->delete( $backup['dest'], true );
		}
		self::$pending_backup = null;
	}

	/**
	 * Restores the backup of an interrupted change. Called when the request dies.
	 *
	 * @return bool Whether something was restored.
	 */
	public static function restore_pending() {
		if ( null === self::$pending_backup ) {
			return false;
		}
		return self::restore( self::$pending_backup );
	}

	/**
	 * Requests the front page once and checks that the connector answers.
	 *
	 * @return bool|null True when healthy, false when broken, null when the site cannot reach itself.
	 */
	private static function health_check() {
		$token = LHC_Crypto::token( 16 );
		set_transient( self::HEALTH_TRANSIENT, $token, 120 );
		$response = wp_remote_get(
			add_query_arg( self::HEALTH_PARAM, $token, home_url( '/' ) ),
			array(
				'timeout'     => 30,
				'redirection' => 2,
				/** This filter is documented in wp-includes/class-wp-http-streams.php */
				'sslverify'   => apply_filters( 'https_local_ssl_verify', false ),
				'headers'     => array( 'Cache-Control' => 'no-cache' ),
			)
		);
		delete_transient( self::HEALTH_TRANSIENT );
		if ( is_wp_error( $response ) ) {
			return null;
		}
		$code = (int) wp_remote_retrieve_response_code( $response );
		$body = (string) wp_remote_retrieve_body( $response );
		if ( false !== strpos( $body, self::HEALTH_ANSWER ) ) {
			return true;
		}
		// Server errors and the WordPress error screen mean the new code broke the site.
		// Anything else (login walls, maintenance pages, caches) cannot be judged from here.
		if ( $code >= 500 || false !== strpos( $body, 'wp-die-message' ) ) {
			return false;
		}
		return null;
	}
}
