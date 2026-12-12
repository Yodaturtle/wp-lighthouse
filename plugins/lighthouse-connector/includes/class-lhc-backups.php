<?php
/**
 * Reads what the backup plugins of the site know about their last backup.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Backup state of the site, as the active backup plugins record it. Nothing is changed and no
 * backup is started; only the plugins' own records are read.
 */
class LHC_Backups {

	/**
	 * The backup plugins Lighthouse can read, by plugin file.
	 *
	 * @return array file => [ key, name ]
	 */
	public static function known() {
		return array(
			'updraftplus/updraftplus.php' => array( 'updraftplus', 'UpdraftPlus' ),
			'backwpup/backwpup.php'       => array( 'backwpup', 'BackWPup' ),
			'wpvivid-backuprestore/wpvivid-backuprestore.php' => array( 'wpvivid', 'WPvivid Backup' ),
			'all-in-one-wp-migration/all-in-one-wp-migration.php' => array( 'ai1wm', 'All-in-One WP Migration' ),
			'duplicator/duplicator.php'   => array( 'duplicator', 'Duplicator' ),
		);
	}

	/**
	 * The state of every active backup plugin Lighthouse can read.
	 *
	 * Each entry: plugin, name, last (time of the last backup, 0 for none), ok (true, false,
	 * or null when the plugin does not record the outcome), database and files (whether the
	 * last backup holds them, null when unknown), remote (whether it is stored off the web
	 * server), schedule (an interval name, "manual", or "" when unknown).
	 *
	 * @return array[]
	 */
	public static function status() {
		if ( ! function_exists( 'is_plugin_active' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		$out = array();
		foreach ( self::known() as $file => $info ) {
			if ( ! is_plugin_active( $file ) ) {
				continue;
			}
			$entry = array(
				'plugin'   => $info[0],
				'name'     => $info[1],
				'last'     => 0,
				'ok'       => null,
				'database' => null,
				'files'    => null,
				'remote'   => null,
				'schedule' => '',
			);
			try {
				$entry = array_merge( $entry, (array) call_user_func( array( __CLASS__, 'read_' . $info[0] ) ) );
			} catch ( Throwable $e ) {
				$entry['error'] = __( 'The details of the plugin could not be read.', 'lighthouse-connector' );
			}
			$out[] = $entry;
		}
		return $out;
	}

	/**
	 * UpdraftPlus: the record of the last backup and the chosen storage.
	 *
	 * @return array
	 */
	private static function read_updraftplus() {
		$last = get_option( 'updraft_last_backup', array() );
		$out  = array();
		if ( is_array( $last ) && ! empty( $last['backup_time'] ) ) {
			$parts           = isset( $last['backup_array'] ) && is_array( $last['backup_array'] ) ? array_keys( $last['backup_array'] ) : array();
			$out['last']     = (int) $last['backup_time'];
			$out['ok']       = ! empty( $last['success'] );
			$out['database'] = in_array( 'db', $parts, true );
			$out['files']    = (bool) array_intersect( $parts, array( 'plugins', 'themes', 'uploads', 'others', 'wpcore', 'more' ) );
		}
		$services        = array_filter(
			(array) get_option( 'updraft_service', array() ),
			function ( $s ) {
				return is_string( $s ) && '' !== $s && 'none' !== $s;
			}
		);
		$out['remote']   = (bool) $services;
		$files           = (string) get_option( 'updraft_interval', 'manual' );
		$db              = (string) get_option( 'updraft_interval_database', $files );
		$out['schedule'] = 'manual' === $files && 'manual' === $db ? 'manual' : ( 'manual' !== $db ? $db : $files );
		return $out;
	}

	/**
	 * BackWPup: the jobs with their last run. BackWPup keeps the outcome only in its logs, so
	 * whether the run succeeded stays open.
	 *
	 * @return array
	 */
	private static function read_backwpup() {
		$jobs = get_site_option( 'backwpup_jobs', array() );
		$out  = array(
			'last'     => 0,
			'database' => false,
			'files'    => false,
			'remote'   => false,
			'schedule' => 'manual',
		);
		$any  = false;
		foreach ( is_array( $jobs ) ? $jobs : array() as $job ) {
			if ( ! is_array( $job ) ) {
				continue;
			}
			$types = isset( $job['type'] ) ? (array) $job['type'] : array();
			if ( ! array_intersect( $types, array( 'DBDUMP', 'FILE' ) ) ) {
				continue;
			}
			$any = true;
			// The run is recorded at its start; its duration only once it has finished.
			$ran = ! empty( $job['lastrun'] ) && ! empty( $job['lastruntime'] ) ? (int) $job['lastrun'] : 0;
			if ( $ran > $out['last'] ) {
				$out['last'] = $ran;
			}
			if ( $ran ) {
				$out['database'] = $out['database'] || in_array( 'DBDUMP', $types, true );
				$out['files']    = $out['files'] || in_array( 'FILE', $types, true );
			}
			$targets = isset( $job['destinations'] ) ? array_diff( (array) $job['destinations'], array( 'FOLDER' ) ) : array();
			if ( $targets ) {
				$out['remote'] = true;
			}
			if ( ! empty( $job['activetype'] ) ) {
				$out['schedule'] = 'scheduled';
			}
		}
		if ( ! $any ) {
			return array( 'schedule' => 'manual' );
		}
		return $out;
	}

	/**
	 * WPvivid: the list of finished backups.
	 *
	 * @return array
	 */
	private static function read_wpvivid() {
		$list = get_option( 'wpvivid_backup_list', array() );
		$out  = array(
			'last'   => 0,
			'remote' => false,
		);
		foreach ( is_array( $list ) ? $list : array() as $backup ) {
			if ( ! is_array( $backup ) || empty( $backup['create_time'] ) ) {
				continue;
			}
			if ( (int) $backup['create_time'] > $out['last'] ) {
				$out['last']   = (int) $backup['create_time'];
				$out['ok']     = true;
				$out['remote'] = ! empty( $backup['remote'] );
			}
		}
		$schedule        = get_option( 'wpvivid_schedule_setting', array() );
		$out['schedule'] = is_array( $schedule ) && ! empty( $schedule['enable'] ) ? ( isset( $schedule['recurrence'] ) ? (string) $schedule['recurrence'] : 'scheduled' ) : 'manual';
		return $out;
	}

	/**
	 * All-in-One WP Migration: the newest backup file in its folder. A backup holds the whole
	 * site and stays on the web server.
	 *
	 * @return array
	 */
	private static function read_ai1wm() {
		$dir = defined( 'AI1WM_BACKUPS_PATH' ) ? AI1WM_BACKUPS_PATH : (string) get_option( 'ai1wm_backups_path', '' );
		if ( '' === $dir ) {
			$dir = WP_CONTENT_DIR . '/ai1wm-backups';
		}
		$newest = 0;
		foreach ( (array) glob( rtrim( $dir, '/\\' ) . '/*.wpress' ) as $file ) {
			$time = (int) @filemtime( $file ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may vanish meanwhile.
			if ( $time > $newest ) {
				$newest = $time;
			}
		}
		return array(
			'last'     => $newest,
			'ok'       => $newest ? true : null,
			'database' => $newest ? true : null,
			'files'    => $newest ? true : null,
			'remote'   => false,
			'schedule' => 'manual',
		);
	}

	/**
	 * Duplicator: the newest finished package.
	 *
	 * @return array
	 */
	private static function read_duplicator() {
		global $wpdb;
		$out = array(
			'last'     => 0,
			'remote'   => false,
			'schedule' => 'manual',
		);
		foreach ( array( 'duplicator_backups', 'duplicator_packages' ) as $name ) {
			$table = $wpdb->base_prefix . $name;
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery, WordPress.DB.DirectDatabaseQuery.NoCaching -- table of another plugin.
			if ( $wpdb->get_var( $wpdb->prepare( 'SHOW TABLES LIKE %s', $wpdb->esc_like( $table ) ) ) !== $table ) {
				continue;
			}
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery, WordPress.DB.DirectDatabaseQuery.NoCaching, WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- table of another plugin, name from the prefix.
			$created = $wpdb->get_var( "SELECT `created` FROM `{$table}` WHERE `status` = 100 ORDER BY `created` DESC LIMIT 1" );
			if ( $created ) {
				$time = strtotime( $created . ' UTC' );
				if ( $time && $time > $out['last'] ) {
					$out['last']     = $time;
					$out['ok']       = true;
					$out['database'] = true;
					$out['files']    = true;
				}
			}
		}
		return $out;
	}
}
