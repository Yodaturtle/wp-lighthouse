<?php
/**
 * Removes what the connector stored: when Lighthouse removes it and when the plugin is deleted.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Names everything the connector keeps on the site and removes it. The class stands on its own,
 * so it also runs while the plugin itself is not loaded.
 */
class LHC_Cleanup {

	/**
	 * Most connections a site can have.
	 */
	const MAX_SLOTS = 8;

	/**
	 * Options every connection has; from the second connection on with the number of its slot.
	 */
	const SLOT_OPTIONS = array( 'lhc_state', 'lhc_caps', 'lhc_nonces', 'lhc_log', 'lhc_outbox', 'lhc_catalog' );

	/**
	 * Options of the site as a whole.
	 */
	const SITE_OPTIONS = array( 'lhc_events', 'lhc_health', 'lhc_packs', 'lhc_parts', 'lhc_backup', 'lhc_managed', 'lhc_queue', 'lhc_poll_lock', 'lhc_scan', 'lhc_harden', 'lhc_features', 'lhc_slots', 'lhc_global', 'lhc_recovery', 'lhc_owners', 'lhc_admin_menu', 'lhc_staging', 'lhc_embed_log', 'lhc_embed_origins', 'lhc_embed_header', 'lhc_trusted_proxies', 'lhc_proxy_seen', 'lhc_tech_sessions_ended', 'lhc_shared_security', 'lhc_site_uid', 'lhc_custom_caps', 'lhc_headers', 'lhc_headers_state', 'lhc_headers_backup', 'lhc_boot', 'lhc_activity_db', 'lhc_activity_fails', 'lhc_login_since' );

	/**
	 * Scheduled events.
	 */
	const HOOKS = array( 'lhc_heartbeat', 'lhc_poll', 'lhc_poll_now', 'lhc_queue_run', 'lhc_health_check', 'lhc_activity_ping' );

	/**
	 * The option of a connection.
	 *
	 * @param string $base Name for the first connection.
	 * @param int    $slot Number of the connection.
	 * @return string
	 */
	public static function option( $base, $slot ) {
		return $slot > 1 ? $base . '_' . $slot : $base;
	}

	/**
	 * Deletes options, transients, schedules, files and backups of the connector. The technical
	 * users are removed before, while their connections are still known.
	 */
	public static function run() {
		global $wpdb;
		for ( $slot = 1; $slot <= self::MAX_SLOTS; $slot++ ) {
			foreach ( self::SLOT_OPTIONS as $base ) {
				delete_option( self::option( $base, $slot ) );
			}
		}
		// The archives that still wait to be fetched go with their files.
		LHC_Pack::clear();
		LHC_Files::prune( true );
		LHC_Backup::clear();
		LHC_Restore::clear();
		foreach ( self::SITE_OPTIONS as $option ) {
			delete_option( $option );
		}
		delete_metadata( 'user', 0, LHC_Security::LAST_LOGIN, '', true );
		// The activity log has a table of its own.
		$table = $wpdb->prefix . 'lhc_activity';
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching,WordPress.DB.DirectDatabaseQuery.SchemaChange,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- own table.
		$wpdb->query( "DROP TABLE IF EXISTS {$table}" );
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching -- transients with generated names.
		$names = $wpdb->get_col( "SELECT option_name FROM {$wpdb->options} WHERE option_name LIKE '%transient%lhc%'" );
		foreach ( (array) $names as $name ) {
			if ( 0 === strpos( $name, '_transient_lhc_' ) || 0 === strpos( $name, '_transient_timeout_lhc_' ) ) {
				delete_option( $name );
			}
		}
		foreach ( self::HOOKS as $hook ) {
			wp_clear_scheduled_hook( $hook );
		}
		self::remove_files();
	}

	/**
	 * Removes what the connector wrote outside the database.
	 */
	private static function remove_files() {
		require_once ABSPATH . 'wp-admin/includes/file.php';
		// The must-use file for the visitor's address behind trusted proxies.
		$loader = trailingslashit( defined( 'WPMU_PLUGIN_DIR' ) ? WPMU_PLUGIN_DIR : WP_CONTENT_DIR . '/mu-plugins' ) . 'lighthouse-connector-proxy.php';
		if ( is_file( $loader ) ) {
			wp_delete_file( $loader );
		}
		// The lock against PHP in the upload folder, if the protective switch wrote it.
		$uploads = wp_upload_dir( null, false );
		if ( ! empty( $uploads['basedir'] ) ) {
			self::remove_block( trailingslashit( $uploads['basedir'] ) . '.htaccess', 'Lighthouse', true );
		}
		// The block of the security headers in the .htaccess of the site.
		self::remove_block( trailingslashit( get_home_path() ) . '.htaccess', 'WP Lighthouse', false );
		// Copies kept for rolling back an update.
		$backups = WP_CONTENT_DIR . '/upgrade-temp-backup/lighthouse';
		if ( is_dir( $backups ) && WP_Filesystem() ) {
			global $wp_filesystem;
			$wp_filesystem->delete( $backups, true );
		}
	}

	/**
	 * Takes a marked block out of a file of the web server.
	 *
	 * @param string $file   Path of the file.
	 * @param string $marker Name in the BEGIN and END line.
	 * @param bool   $drop   Whether the file goes when nothing else is left in it.
	 */
	private static function remove_block( $file, $marker, $drop ) {
		if ( ! is_file( $file ) || ! is_writable( $file ) ) {
			return;
		}
		$rules = (string) file_get_contents( $file ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- local file.
		$rest  = preg_replace( '/\R?# BEGIN ' . preg_quote( $marker, '/' ) . '\R.*?# END ' . preg_quote( $marker, '/' ) . '\R?/s', $drop ? "\n" : '', $rules );
		if ( null === $rest || $rest === $rules ) {
			return;
		}
		if ( $drop && '' === trim( $rest ) ) {
			wp_delete_file( $file );
			return;
		}
		file_put_contents( $file, $drop ? ltrim( $rest, "\n" ) : $rest ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_system_operations_file_put_contents -- the file of the web server.
	}
}
