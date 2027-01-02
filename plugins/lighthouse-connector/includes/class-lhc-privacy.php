<?php
/**
 * Privacy report of the connector.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * The register of the kinds of data the connector stores on the site, logs or passes on, and
 * the report built from it: a tab in the settings of the connector, a Markdown export and a
 * read-only tab in Lighthouse. It describes kinds of data, never the data of a person.
 *
 * Whoever adds an option, a transient, a user meta key or a cookie classifies it in stored();
 * unclassified() names what the database holds without a classification, and the report
 * shows it.
 */
class LHC_Privacy {

	const NOT_PERSONAL = '-';

	/**
	 * Hooks.
	 */
	public static function init() {
		add_action( 'admin_post_lhc_privacy_export', array( __CLASS__, 'export' ) );
	}

	/**
	 * Everything the connector keeps in the database or in the browser, by name: the category
	 * of the report it belongs to, or NOT_PERSONAL. Names that end in "*" are prefixes; options
	 * of a connection carry the number of the connection as a suffix.
	 *
	 * @return array<string,string>
	 */
	public static function stored() {
		return array(
			// Options of a connection.
			'lhc_state'                        => self::NOT_PERSONAL,
			'lhc_caps'                         => self::NOT_PERSONAL,
			'lhc_nonces'                       => self::NOT_PERSONAL,
			'lhc_log'                          => 'log',
			'lhc_outbox'                       => 'queue',
			'lhc_catalog'                      => self::NOT_PERSONAL,
			// Options of the site.
			'lhc_managed'                      => self::NOT_PERSONAL,
			'lhc_queue'                        => 'queue',
			'lhc_poll_lock'                    => self::NOT_PERSONAL,
			'lhc_scan'                         => self::NOT_PERSONAL,
			'lhc_harden'                       => self::NOT_PERSONAL,
			'lhc_features'                     => self::NOT_PERSONAL,
			'lhc_events'                       => 'events',
			'lhc_health'                       => self::NOT_PERSONAL,
			'lhc_packs'                        => self::NOT_PERSONAL,
			'lhc_parts'                        => self::NOT_PERSONAL,
			'lhc_backup'                       => 'transfer',
			'lhc_boot'                         => self::NOT_PERSONAL,
			'lhc_slots'                        => self::NOT_PERSONAL,
			'lhc_global'                       => self::NOT_PERSONAL,
			'lhc_owners'                       => self::NOT_PERSONAL,
			'lhc_recovery'                     => 'log',
			'lhc_admin_menu'                   => self::NOT_PERSONAL,
			'lhc_staging'                      => 'staging',
			'lhc_embed_log'                    => 'sign_in',
			'lhc_embed_origins'                => self::NOT_PERSONAL,
			'lhc_embed_header'                 => self::NOT_PERSONAL,
			'lhc_trusted_proxies'              => self::NOT_PERSONAL,
			'lhc_proxy_seen'                   => self::NOT_PERSONAL,
			'lhc_tech_sessions_ended'          => self::NOT_PERSONAL,
			'lhc_shared_security'              => self::NOT_PERSONAL,
			'lhc_site_uid'                     => self::NOT_PERSONAL,
			'lhc_custom_caps'                  => self::NOT_PERSONAL,
			'lhc_headers'                      => self::NOT_PERSONAL,
			'lhc_headers_state'                => self::NOT_PERSONAL,
			'lhc_headers_backup'               => self::NOT_PERSONAL,
			'lhc_activity_db'                  => self::NOT_PERSONAL,
			'lhc_activity_fails'               => 'activity',
			'lhc_login_since'                  => self::NOT_PERSONAL,
			// Transients.
			'_transient_lhc_lt_*'              => 'sign_in',
			'_transient_lhc_notice_*'          => self::NOT_PERSONAL,
			'_transient_lhc_provision_retry'   => self::NOT_PERSONAL,
			'_transient_lhc_health_*'          => self::NOT_PERSONAL,
			'_transient_lhc_rest_map'          => self::NOT_PERSONAL,
			'_transient_lhc_recovery_failures' => self::NOT_PERSONAL,
			'_transient_lhc_dir_listing'       => self::NOT_PERSONAL,
			'_transient_lhc_pull_kicked'       => self::NOT_PERSONAL,
			'_transient_lhc_pull_session'      => self::NOT_PERSONAL,
			'_transient_lhc_headers_probe'     => self::NOT_PERSONAL,
			'_transient_lhc_headers_checked'   => self::NOT_PERSONAL,
			'_transient_lhc_headers_lock'      => self::NOT_PERSONAL,
			// User meta, cookie and table; they are not found in the options and are listed for the record.
			'usermeta:lhc_tech_user'           => self::NOT_PERSONAL,
			'usermeta:' . LHC_Admin::MODE_META => 'display',
			'usermeta:lhc_last_login'          => 'last_login',
			'cookie:' . LHC_Embed::COOKIE      => 'sign_in',
			'table:lhc_activity'               => 'activity',
		);
	}

	/**
	 * Names in the options table that belong to the connector and are not classified.
	 *
	 * @return string[]
	 */
	public static function unclassified() {
		global $wpdb;
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery,WordPress.DB.DirectDatabaseQuery.NoCaching -- lists option names, no values.
		$names  = $wpdb->get_col( "SELECT option_name FROM {$wpdb->options} WHERE option_name LIKE 'lhc\\_%' OR option_name LIKE '\\_transient\\_lhc\\_%' OR option_name LIKE '\\_transient\\_timeout\\_lhc\\_%'" );
		$stored = self::stored();
		$open   = array();
		foreach ( (array) $names as $name ) {
			$name = (string) preg_replace( '/^_transient_timeout_/', '_transient_', $name );
			// Options of a further connection end in its number.
			$base = (string) preg_replace( '/_[2-8]$/', '', $name );
			if ( isset( $stored[ $name ] ) || isset( $stored[ $base ] ) ) {
				continue;
			}
			$known = false;
			foreach ( $stored as $pattern => $category ) {
				if ( '*' === substr( $pattern, -1 ) && 0 === strpos( $name, substr( $pattern, 0, -1 ) ) ) {
					$known = true;
					break;
				}
			}
			if ( ! $known ) {
				$open[ $name ] = true;
			}
		}
		$open = array_keys( $open );
		sort( $open );
		return $open;
	}

	/**
	 * The report of the connector in the structure "privacy-report/1", with the settings in force.
	 *
	 * @return array
	 */
	public static function report() {
		$days      = LHC_State::log_days();
		$activity  = LHC_Activity::days();
		$field     = function ( $name, ...$flags ) {
			return array(
				'name'  => $name,
				'flags' => $flags,
			);
		};
		$term      = function ( $term, $text = '' ) {
			return array(
				'term' => $term,
				'text' => $text,
			);
		};
		$setting   = __( 'Lighthouse → Retention', 'lighthouse-connector' );
		$uninstall = __( 'Removing the connector deletes everything it stored.', 'lighthouse-connector' );
		$admins    = __( 'Administrators of the site', 'lighthouse-connector' );
		// One recipient per connected instance.
		$to      = function ( $data, $purpose ) {
			$out = array();
			foreach ( LHC_State::paired_slots() as $slot ) {
				$state = LHC_State::state_of( $slot );
				$name  = ! empty( $state['instance_name'] ) ? (string) $state['instance_name'] : 'Lighthouse';
				$host  = ! empty( $state['url'] ) ? (string) wp_parse_url( (string) $state['url'], PHP_URL_HOST ) : '';
				$out[] = array(
					'recipient' => '' !== $host ? sprintf( '%s (%s)', $name, $host ) : $name,
					'kind'      => 'own_application',
					'data'      => $data,
					'purpose'   => $purpose,
					'location'  => 'unknown',
					'country'   => '',
					'state'     => 'active',
				);
			}
			return $out;
		};
		$period  = function ( $text, $forever ) use ( $days, $setting ) {
			return 0 === $days
				? array(
					'kind'    => 'forever',
					'setting' => $setting,
					'text'    => $forever,
				)
				: array(
					'kind'    => 'period',
					'value'   => $days,
					'unit'    => 'days',
					'from'    => 'created',
					'setting' => $setting,
					'text'    => $text,
				);
		};
		$roles   = LHC_Admin::overview_roles();
		$staging = get_option( LHC_Staging::OPTION );

		$categories = array(
			array(
				'id'        => 'transfer',
				'title'     => __( 'Data of the site passed on to Lighthouse', 'lighthouse-connector' ),
				'type'      => 'content',
				'persons'   => array( __( 'Users and authors of the site', 'lighthouse-connector' ), __( 'Authors of comments', 'lighthouse-connector' ) ),
				'fields'    => array(
					$field( __( 'Versions, plugins and themes with their makers, number of users per role and of comments, settings that matter for privacy and security facts of the site (regularly)', 'lighthouse-connector' ) ),
					$field( __( 'User accounts: login name, name, e-mail address, roles, time of registration (on request)', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Content (on request)', 'lighthouse-connector' ), 'free_text' ),
					$field( __( 'Comments with name, e-mail address, website and IP address of their authors (on request)', 'lighthouse-connector' ), 'free_text', 'identifier' ),
					$field( __( 'Media (on request)', 'lighthouse-connector' ) ),
					$field( __( 'Folders of plugins and themes as an archive (on request)', 'lighthouse-connector' ) ),
					$field( __( 'Files of the WordPress folder, with the module “files” (on request)', 'lighthouse-connector' ), 'free_text' ),
					$field( __( 'The whole database and all files as a backup, with the module “backup” (on request); one part at a time lies in a temporary folder until Lighthouse has fetched it', 'lighthouse-connector' ), 'free_text' ),
					$field( __( 'A backup of another site, with the module “restore” (on request): its archives lie in a temporary folder until they are unpacked over this site; the connection of this site is kept aside there meanwhile', 'lighthouse-connector' ), 'free_text' ),
					$field( __( 'Settings (on request)', 'lighthouse-connector' ) ),
				),
				'purpose'   => __( 'Managing, updating and assessing the site from Lighthouse.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'other', __( 'Read from WordPress', 'lighthouse-connector' ) ) ),
				'storage'   => array( $term( 'other', __( 'Not stored by the connector; the data stay in WordPress', 'lighthouse-connector' ) ) ),
				'retention' => array(
					'kind' => 'none',
					'text' => __( 'Not stored by the connector.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'automatic', __( 'Nothing to delete: the connector keeps none of it.', 'lighthouse-connector' ) ),
				'access'    => array( __( 'People in Lighthouse with the rights for this site, as far as the connection is permitted to', 'lighthouse-connector' ) ),
				'transfer'  => $to( __( 'Inventory; on request user accounts, content, comments, media and settings', 'lighthouse-connector' ), __( 'Managing the site. Every message is signed; only a connected instance gets an answer.', 'lighthouse-connector' ) ),
				'note'      => $roles
					/* translators: %s: role names */
					? sprintf( __( 'The user overview of Lighthouse lists accounts with these roles only: %s.', 'lighthouse-connector' ), implode( ', ', $roles ) )
					: __( 'The user overview of Lighthouse lists the accounts of all roles.', 'lighthouse-connector' ),
			),
			array(
				'id'        => 'staging',
				'title'     => __( 'Staging copy', 'lighthouse-connector' ),
				'type'      => 'content',
				'persons'   => array( __( 'Everybody whose data the site holds', 'lighthouse-connector' ) ),
				'fields'    => array(
					$field( __( 'Full copy of the database, user accounts included', 'lighthouse-connector' ), 'free_text', 'identifier' ),
					$field( __( 'Copy of the files of the site', 'lighthouse-connector' ) ),
				),
				'purpose'   => __( 'Trying out updates and changes without touching the live site.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'other', __( 'Copied from the site on request from Lighthouse', 'lighthouse-connector' ) ) ),
				'storage'   => array(
					$term( 'database', __( 'Same database with a table prefix of its own', 'lighthouse-connector' ) ),
					$term( 'files', __( 'A folder of the same webspace', 'lighthouse-connector' ) ),
				),
				'retention' => array(
					'kind' => 'forever',
					'text' => __( 'Until the copy is removed from Lighthouse. There is no automatic deletion.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'manual', __( 'From Lighthouse.', 'lighthouse-connector' ) ),
				'access'    => array( __( 'Signed-in users of the copy (it sends no mail and is closed to visitors)', 'lighthouse-connector' ) ),
				'note'      => is_array( $staging ) && $staging
					? __( 'A staging copy exists or is being built.', 'lighthouse-connector' )
					: __( 'There is no staging copy at present.', 'lighthouse-connector' ),
			),
			array(
				'id'        => 'log',
				'title'     => __( 'Log of commands', 'lighthouse-connector' ),
				'type'      => 'logs',
				'persons'   => array(
					__( 'People who manage the site through Lighthouse', 'lighthouse-connector' ),
					__( 'Administrators who change the settings of the connector', 'lighthouse-connector' ),
				),
				'fields'    => array(
					$field( __( 'Time', 'lighthouse-connector' ) ),
					$field( __( 'Command', 'lighthouse-connector' ) ),
					$field( __( 'Name of the account that triggered it', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Result and a short message', 'lighthouse-connector' ) ),
					$field( __( 'Time and login of the last use of the recovery key', 'lighthouse-connector' ), 'identifier' ),
				),
				'purpose'   => __( 'Tracing what was done on the site from Lighthouse.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'external', __( 'Sent by Lighthouse with every command', 'lighthouse-connector' ) ), $term( 'system' ) ),
				'storage'   => array( $term( 'database', __( 'Options of the site', 'lighthouse-connector' ) ) ),
				'retention' => $period(
					/* translators: 1: number of days, 2: number of entries, 3: where the setting is */
					sprintf( __( '%1$d days, at most %2$d entries per connection (setting: %3$s).', 'lighthouse-connector' ), $days, LHC_State::LOG_SIZE, $setting ),
					/* translators: 1: number of entries, 2: where the setting is */
					sprintf( __( 'For good, at most %1$d entries per connection (setting: %2$s).', 'lighthouse-connector' ), LHC_State::LOG_SIZE, $setting )
				),
				'deletion'  => 0 === $days
					? $term( 'none', __( 'The period is set to “for good”; the oldest entries go when the limit is reached, all of them with the connection.', 'lighthouse-connector' ) . ' ' . $uninstall )
					: $term( 'automatic', __( 'Also with the connection when it is removed.', 'lighthouse-connector' ) . ' ' . $uninstall ),
				'access'    => array( $admins ),
			),
			array(
				'id'        => 'events',
				'title'     => __( 'Changes made on the site itself', 'lighthouse-connector' ),
				'type'      => 'logs',
				'persons'   => array(
					__( 'Administrators who change plugins, themes or administrator accounts on the site', 'lighthouse-connector' ),
					__( 'People named in e-mails of WordPress that are reported to Lighthouse instead of sent', 'lighthouse-connector' ),
				),
				'fields'    => array(
					$field( __( 'Time', 'lighthouse-connector' ) ),
					$field( __( 'What changed: plugin, theme, WordPress or administrator account, with name and version', 'lighthouse-connector' ) ),
					$field( __( 'Login of the account that made the change', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Subject and text of reported e-mails', 'lighthouse-connector' ), 'free_text' ),
				),
				'purpose'   => __( 'Showing in Lighthouse what was changed on the site without Lighthouse.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'system' ) ),
				'storage'   => array( $term( 'database', __( 'Options of the site', 'lighthouse-connector' ) ) ),
				'retention' => $period(
					/* translators: 1: number of days, 2: number of entries, 3: where the setting is */
					sprintf( __( '%1$d days, at most %2$d entries (setting: %3$s).', 'lighthouse-connector' ), $days, LHC_Events::KEEP, $setting ),
					/* translators: 1: number of entries, 2: where the setting is */
					sprintf( __( 'For good, at most %1$d entries (setting: %2$s).', 'lighthouse-connector' ), LHC_Events::KEEP, $setting )
				),
				'deletion'  => 0 === $days
					? $term( 'none', __( 'The period is set to “for good”; the oldest entries go when the limit is reached.', 'lighthouse-connector' ) . ' ' . $uninstall )
					: $term( 'automatic', $uninstall ),
				'access'    => array( $admins ),
				'transfer'  => $to( __( 'The changes; the login of the account only to an instance with the module “Users”; reported e-mails only to the primary instance', 'lighthouse-connector' ), __( 'Notifications in Lighthouse.', 'lighthouse-connector' ) ),
			),
			array(
				'id'        => 'activity',
				'title'     => __( 'Activity of the site', 'lighthouse-connector' ),
				'type'      => 'logs',
				'persons'   => array(
					__( 'People who sign in to the site or change it: users, authors, administrators', 'lighthouse-connector' ),
					__( 'Accounts with failed sign-ins', 'lighthouse-connector' ),
				),
				'fields'    => array(
					$field( __( 'Time and kind of the activity, how it came (backend, REST API, command line, schedule, Lighthouse)', 'lighthouse-connector' ) ),
					$field( __( 'Login of the account that acted; for sessions opened from Lighthouse also the name of the person there', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Sign-ins and sign-outs; failed sign-ins of existing accounts, counted per quarter of an hour; no IP addresses', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Title, type and changed fields of content, terms and menus; old and new title, status, address and author', 'lighthouse-connector' ) ),
					$field( __( 'Changed text of content as a comparison of the changed passages (stays on the site, shown in Lighthouse on request with the module “content”)', 'lighthouse-connector' ), 'free_text' ),
					$field( __( 'File name, type and size of uploaded media (not the file)', 'lighthouse-connector' ) ),
					$field( __( 'Moderation of comments without text and name of the author', 'lighthouse-connector' ) ),
					$field( __( 'Accounts created, changed or deleted, with old and new e-mail address and name; changes of roles and passwords (not the password)', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Settings: old and new value of settings of WordPress, only the names of other settings', 'lighthouse-connector' ) ),
					$field( __( 'Plugins, themes, WordPress, files saved in the file editor, exports and imports, privacy requests by number', 'lighthouse-connector' ) ),
				),
				'purpose'   => __( 'Tracing who changed what on the site; notifications in Lighthouse.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'system' ) ),
				'storage'   => array( $term( 'database', __( 'Table “lhc_activity” of the site', 'lighthouse-connector' ) ) ),
				'retention' => 0 === $activity
					? array(
						'kind'    => 'forever',
						'setting' => $setting,
						/* translators: 1: number of entries, 2: where the setting is */
						'text'    => sprintf( __( 'For good, at most %1$d entries (setting: %2$s).', 'lighthouse-connector' ), LHC_Activity::MAX_ROWS, $setting ),
					)
					: array(
						'kind'    => 'period',
						'value'   => $activity,
						'unit'    => 'days',
						'from'    => 'created',
						'setting' => $setting,
						/* translators: 1: number of days, 2: number of entries, 3: where the setting is */
						'text'    => sprintf( __( '%1$d days, at most %2$d entries (setting: %3$s).', 'lighthouse-connector' ), $activity, LHC_Activity::MAX_ROWS, $setting ),
					),
				'deletion'  => 0 === $activity
					? $term( 'none', __( 'The period is set to “for good”; the oldest entries go when the limit is reached.', 'lighthouse-connector' ) . ' ' . $uninstall )
					: $term( 'automatic', $uninstall ),
				'access'    => array( __( 'Connected Lighthouse instances with the module “activity”', 'lighthouse-connector' ) ),
				'transfer'  => $to( __( 'The entries, except the comparisons of texts; these only on request to an instance that also has the module “content”', 'lighthouse-connector' ), __( 'Activity log and notifications in Lighthouse.', 'lighthouse-connector' ) ),
				'note'      => LHC_Activity::enabled()
					? __( 'A connection has the module “activity” switched on: the activity is noted.', 'lighthouse-connector' )
					: __( 'No connection has the module “activity” switched on: nothing is noted.', 'lighthouse-connector' ),
			),
			array(
				'id'        => 'last_login',
				'title'     => __( 'Last sign-in of accounts', 'lighthouse-connector' ),
				'type'      => 'accounts',
				'persons'   => array( __( 'Users of the site who sign in', 'lighthouse-connector' ) ),
				/* translators: %s: name of the user meta key */
				'fields'    => array( $field( sprintf( __( 'Time of the last sign-in per account, as user meta “%s”', 'lighthouse-connector' ), LHC_Security::LAST_LOGIN ) ) ),
				/* translators: %d: number of days */
				'purpose'   => sprintf( __( 'Finding accounts that may write content and have not signed in for %d days.', 'lighthouse-connector' ), LHC_Security::STALE_DAYS ),
				'origin'    => array( $term( 'system' ) ),
				'storage'   => array( $term( 'database', __( 'User meta of the site', 'lighthouse-connector' ) ) ),
				'retention' => array(
					'kind' => 'with_object',
					'text' => __( 'Replaced with every sign-in; until the account is deleted.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'with_object', __( 'With the account.', 'lighthouse-connector' ) . ' ' . $uninstall ),
				'access'    => array( $admins ),
				'transfer'  => $to( __( 'Login names of accounts that may write content and have not signed in for that long; not the times', 'lighthouse-connector' ), __( 'Security finding in Lighthouse.', 'lighthouse-connector' ) ),
			),
			array(
				'id'        => 'sign_in',
				'title'     => __( 'Backend sign-in from Lighthouse', 'lighthouse-connector' ),
				'type'      => 'sessions',
				'persons'   => array(
					__( 'People who open the backend of the site from Lighthouse', 'lighthouse-connector' ),
				),
				'fields'    => array(
					$field( __( 'One-time sign-in token with the name and e-mail address of the account that asked for it (60 seconds)', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'WordPress session of the technical user, where a connection allows signing in as the Lighthouse user (at most 8 hours)', 'lighthouse-connector' ) ),
					$field( __( 'Cookie “lhc_embed” of a session shown inside Lighthouse (until the browser is closed)', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'The last 20 notes about such sessions: time, event, path', 'lighthouse-connector' ) ),
				),
				'purpose'   => __( 'Signing people in with their own account of the site or, where a connection allows it, as its technical user; showing the backend inside Lighthouse and slowing down repeated rejected requests.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'external', __( 'Sent by Lighthouse', 'lighthouse-connector' ) ), $term( 'system' ) ),
				'storage'   => array(
					$term( 'database', __( 'Options and transients of the site', 'lighthouse-connector' ) ),
					$term( 'cookie', 'lhc_embed' ),
				),
				'retention' => $period(
					/* translators: 1: number of days, 2: where the setting is */
					sprintf( __( 'Notes %1$d days, at most 20 (setting: %2$s); everything else at most 8 hours.', 'lighthouse-connector' ), $days, $setting ),
					/* translators: %s: where the setting is */
					sprintf( __( 'Notes for good, at most 20 (setting: %s); everything else at most 8 hours.', 'lighthouse-connector' ), $setting )
				),
				'deletion'  => 0 === $days
					? $term( 'none', __( 'Notes: the period is set to “for good”. Tokens, sessions and counters expire by themselves.', 'lighthouse-connector' ) . ' ' . $uninstall )
					: $term( 'automatic', $uninstall ),
				'access'    => array(
					__( 'Connected Lighthouse instances (the notes, for diagnosis)', 'lighthouse-connector' ),
					__( 'Nobody for tokens and counters', 'lighthouse-connector' ),
				),
				'transfer'  => $to( __( 'Notes about sessions shown inside Lighthouse', 'lighthouse-connector' ), __( 'Diagnosis.', 'lighthouse-connector' ) ),
			),
			array(
				'id'        => 'queue',
				'title'     => __( 'Queue and pending results', 'lighthouse-connector' ),
				'type'      => 'technical',
				'persons'   => array(
					__( 'People who manage the site through Lighthouse', 'lighthouse-connector' ),
					__( 'Users of the site a command is about', 'lighthouse-connector' ),
				),
				'fields'    => array(
					$field( __( 'Commands waiting to run, with their details', 'lighthouse-connector' ) ),
					$field( __( 'Name of the account that triggered them', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Results waiting to be fetched', 'lighthouse-connector' ) ),
					$field( __( 'What was entered for a user in a command about them, such as login name, name and e-mail address', 'lighthouse-connector' ), 'identifier' ),
				),
				'purpose'   => __( 'Running commands one after another, also for sites Lighthouse cannot reach directly.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'external', __( 'Sent by Lighthouse', 'lighthouse-connector' ) ) ),
				'storage'   => array( $term( 'database', __( 'Options of the site', 'lighthouse-connector' ) ) ),
				'retention' => array(
					'kind' => 'session',
					'text' => __( 'Until the command has run and its result was fetched, usually a few minutes.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'automatic', __( 'Once the result was fetched.', 'lighthouse-connector' ) . ' ' . $uninstall ),
				'access'    => array( __( 'Nobody (the queue is not shown)', 'lighthouse-connector' ) ),
				'transfer'  => $to( __( 'Results of the commands', 'lighthouse-connector' ), __( 'Reporting what a command did.', 'lighthouse-connector' ) ),
			),
			array(
				'id'        => 'connection',
				'title'     => __( 'Connections, settings and technical users', 'lighthouse-connector' ),
				'type'      => 'technical',
				'persons'   => array( __( 'Nobody (the entries are technical; a technical user is an account of the site without a person behind it)', 'lighthouse-connector' ) ),
				'fields'    => array(
					$field( __( 'Name, address and keys of the connected instances', 'lighthouse-connector' ) ),
					$field( __( 'What each instance may do', 'lighthouse-connector' ) ),
					$field( __( 'Switches of the connector and results of the security check', 'lighthouse-connector' ) ),
					$field( __( 'One technical user per connection: login name, display name, random password', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'Copy of the .htaccess from before the connector last changed it', 'lighthouse-connector' ) ),
				),
				'purpose'   => __( 'Operating the connection to Lighthouse.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'external', __( 'Pairing package of Lighthouse', 'lighthouse-connector' ) ), $term( 'admin' ), $term( 'system' ) ),
				'storage'   => array( $term( 'database', __( 'Options and users of the site', 'lighthouse-connector' ) ) ),
				'retention' => array(
					'kind' => 'with_object',
					'text' => __( 'Until the connection is removed.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'with_object', __( 'With the connection: its keys, its log and its technical user.', 'lighthouse-connector' ) . ' ' . $uninstall ),
				'access'    => array( $admins ),
			),
			array(
				'id'        => 'display',
				'title'     => __( 'Display mode of the settings page', 'lighthouse-connector' ),
				'type'      => 'technical',
				'persons'   => array( __( 'Administrators who choose a display mode on the settings page', 'lighthouse-connector' ) ),
				/* translators: %s: name of the user meta key */
				'fields'    => array( $field( sprintf( __( 'The chosen mode (automatic, light or dark) per account, as user meta “%s”', 'lighthouse-connector' ), LHC_Admin::MODE_META ) ) ),
				'purpose'   => __( 'Showing the settings page in the chosen mode.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'self' ) ),
				'storage'   => array( $term( 'database', __( 'User meta of the site', 'lighthouse-connector' ) ) ),
				'retention' => array(
					'kind' => 'with_object',
					'text' => __( 'Until it is changed or the account is deleted.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'with_object', __( 'With the account. Removing the connector keeps it, because other plugins can use the same setting.', 'lighthouse-connector' ) ),
				'access'    => array( __( 'The person themselves', 'lighthouse-connector' ), $admins ),
			),
			array(
				'id'        => 'environment',
				'title'     => __( 'Server logs and backups', 'lighthouse-connector' ),
				'type'      => 'environment',
				'persons'   => array( __( 'Visitors and users of the site', 'lighthouse-connector' ) ),
				'fields'    => array(
					$field( __( 'Requests to the connector in the log of the web server: IP address, time, address', 'lighthouse-connector' ), 'identifier' ),
					$field( __( 'What the connector stored, as part of backups of the site', 'lighthouse-connector' ) ),
				),
				'purpose'   => __( 'Operation and recovery.', 'lighthouse-connector' ),
				'origin'    => array( $term( 'system' ) ),
				'storage'   => array( $term( 'external', __( 'Outside the connector', 'lighthouse-connector' ) ) ),
				'retention' => array(
					'kind' => 'environment',
					'text' => __( 'Determined by the operating environment.', 'lighthouse-connector' ),
				),
				'deletion'  => $term( 'environment' ),
				'access'    => array( __( 'Operator of the server', 'lighthouse-connector' ) ),
			),
		);
		return LHC_Privacy_Report::finish(
			array(
				'application'  => 'WP Lighthouse Connector',
				'kind'         => 'connector',
				'version'      => LHC_VERSION,
				'installation' => home_url(),
				'created'      => wp_date( 'c' ),
				'scope'        => __( 'Data the connector itself stores, processes or passes on. WordPress itself and other plugins keep their own reports.', 'lighthouse-connector' ),
				'categories'   => $categories,
			),
			self::unclassified()
		);
	}

	/**
	 * The report as a Markdown document.
	 *
	 * @return string
	 */
	public static function markdown() {
		return LHC_Privacy_Report::markdown( self::report() );
	}

	/**
	 * Sends the report as a Markdown file.
	 */
	public static function export() {
		if ( ! current_user_can( 'manage_options' ) ) {
			wp_die( esc_html__( 'You are not allowed to do this.', 'lighthouse-connector' ), '', array( 'response' => 403 ) );
		}
		check_admin_referer( 'lhc_privacy_export' );
		nocache_headers();
		header( 'Content-Type: text/markdown; charset=utf-8' );
		header( 'Content-Disposition: attachment; filename="' . sanitize_file_name( __( 'privacy-report', 'lighthouse-connector' ) ) . '-lighthouse-connector-' . wp_date( 'Y-m-d' ) . '.md"' );
		echo self::markdown(); // phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- a text file, not HTML.
		exit;
	}

	/**
	 * Renders the tab of the settings page. It is a report: nothing can be set here. The header
	 * comes first, then the scope, the notices, and one card per category under its type.
	 */
	public static function render() {
		$report = self::report();
		$url    = wp_nonce_url( admin_url( 'admin-post.php?action=lhc_privacy_export' ), 'lhc_privacy_export' );
		$facts  = function ( array $pairs ) {
			foreach ( $pairs as $label => $value ) {
				printf( '<dt>%s</dt><dd>%s</dd>', esc_html( $label ), esc_html( '' !== (string) $value ? $value : '–' ) );
			}
		};
		echo '<div class="lhc-card"><dl class="lhc-facts lhc-privacy-meta">';
		$facts( LHC_Privacy_Report::head( $report ) + array( LHC_Privacy_Report::label( 'head', 'scope' ) => $report['scope'] ) );
		echo '</dl><div class="lhc-actions"><a class="lhc-btn" id="lhc-privacy-export" href="' . esc_url( $url ) . '">' . esc_html__( 'Export as Markdown', 'lighthouse-connector' ) . '</a></div></div>';
		echo '<div class="lhc-card" id="lhc-privacy-notices"><h2>' . esc_html__( 'Points to note', 'lighthouse-connector' ) . '</h2>';
		$notices = LHC_Privacy_Report::notices( $report );
		if ( $notices ) {
			echo '<dl class="lhc-facts">';
			$facts( $notices );
			echo '</dl>';
		} else {
			echo '<p>' . esc_html__( 'None', 'lighthouse-connector' ) . '</p>';
		}
		echo '</div>';
		foreach ( $report['categories'] as $category ) {
			echo '<div class="lhc-card" data-lhc-privacy="' . esc_attr( $category['id'] ) . '"><h2>' . esc_html( $category['title'] ) . '</h2><p class="lhc-privacy-flags">';
			echo '<span class="lhc-badge" data-type="' . esc_attr( $category['type'] ) . '">' . esc_html( LHC_Privacy_Report::label( 'type', $category['type'] ) ) . '</span>';
			foreach ( $category['flags'] as $flag ) {
				$kind = in_array( $flag, LHC_Privacy_Report::NOTICE_FLAGS, true ) ? ' warn' : '';
				echo ' <span class="lhc-badge' . esc_attr( $kind ) . '" data-flag="' . esc_attr( $flag ) . '">' . esc_html( LHC_Privacy_Report::label( 'flag', $flag ) ) . '</span>';
			}
			echo '</p><table class="lhc-privacy"><tbody>';
			foreach ( LHC_Privacy_Report::attributes( $category ) as $label => $value ) {
				echo '<tr><th scope="row">' . esc_html( $label ) . '</th><td>' . esc_html( $value ) . '</td></tr>';
			}
			echo '</tbody></table></div>';
		}
	}

	/**
	 * The report as a read-only tab of the settings, for a Lighthouse that does not read the
	 * structure yet (interface before 2.4): one field per attribute, and the Markdown text.
	 *
	 * @return array{tabs:array,sections:array,fields:array,values:array}
	 */
	public static function for_lighthouse() {
		$tab      = 'privacy';
		$sections = array();
		$fields   = array();
		$values   = array();
		$report   = self::report();
		foreach ( $report['categories'] as $category ) {
			$section              = 'privacy_' . $category['id'];
			$sections[ $section ] = array(
				'label' => $category['title'],
				'tab'   => $tab,
			);
			$n                    = 0;
			foreach ( LHC_Privacy_Report::attributes( $category ) as $label => $value ) {
				$name            = 'privacy_' . $category['id'] . '_' . ( ++$n );
				$fields[]        = array(
					'key'     => $name,
					'label'   => $label,
					'type'    => 'info',
					'section' => $section,
				);
				$values[ $name ] = $value;
			}
		}
		$sections['privacy_export'] = array(
			'label' => __( 'Markdown export', 'lighthouse-connector' ),
			'tab'   => $tab,
		);
		$fields[]                   = array(
			'key'     => 'privacy_markdown',
			'label'   => __( 'Report (Markdown)', 'lighthouse-connector' ),
			'type'    => 'info',
			'section' => 'privacy_export',
		);
		$values['privacy_markdown'] = LHC_Privacy_Report::markdown( $report );
		return array(
			'tabs'     => array( $tab => __( 'GDPR', 'lighthouse-connector' ) ),
			'sections' => $sections,
			'fields'   => $fields,
			'values'   => $values,
		);
	}
}
