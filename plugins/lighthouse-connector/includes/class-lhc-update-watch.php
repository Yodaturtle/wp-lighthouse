<?php
/**
 * Watches whether other code hides updates from WordPress: some plugins empty the stored update
 * data on reading, so the backend and every tool that reads it see no updates. The stored data
 * is compared with what remains after the filters; what is missing is reported, with the
 * plugins that hook in.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Comparison of stored and filtered update data.
 */
class LHC_Update_Watch {

	/**
	 * The update data WordPress keeps, by transient name.
	 */
	const KINDS = array( 'update_plugins', 'update_themes', 'update_core' );

	/**
	 * Saved callbacks of the read short-circuits while the update check runs.
	 *
	 * @var array
	 */
	private static $held = array();

	/**
	 * The update data as stored, without the filters of other code.
	 *
	 * @param string $kind update_plugins, update_themes or update_core.
	 * @return object|null
	 */
	public static function stored( $kind ) {
		if ( wp_using_ext_object_cache() ) {
			$value = wp_cache_get( $kind, 'site-transient' );
		} else {
			global $wpdb;
			$table = is_multisite() ? $wpdb->sitemeta : $wpdb->options;
			$col   = is_multisite() ? 'meta_value' : 'option_value';
			$where = is_multisite() ? 'meta_key' : 'option_name';
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery,WordPress.DB.PreparedSQL.InterpolatedNotPrepared -- names of core tables and columns.
			$raw   = $wpdb->get_var( $wpdb->prepare( "SELECT {$col} FROM {$table} WHERE {$where} = %s LIMIT 1", '_site_transient_' . $kind ) );
			$value = null === $raw ? null : maybe_unserialize( $raw );
		}
		return is_object( $value ) ? $value : null;
	}

	/**
	 * How long ago the update data was last fetched, as stored.
	 *
	 * @return int Seconds, or -1 when nothing was fetched yet.
	 */
	public static function age() {
		$stored = self::stored( 'update_plugins' );
		return isset( $stored->last_checked ) ? max( 0, time() - (int) $stored->last_checked ) : -1;
	}

	/**
	 * Runs a callback with the read short-circuits of the update data taken off, so that code
	 * that pretends a fresh check cannot keep WordPress from checking.
	 *
	 * @param callable $run Callback.
	 */
	public static function unfiltered( $run ) {
		global $wp_filter;
		self::$held = array();
		foreach ( self::KINDS as $kind ) {
			$hook = 'pre_site_transient_' . $kind;
			if ( isset( $wp_filter[ $hook ] ) ) {
				self::$held[ $hook ] = $wp_filter[ $hook ];
				unset( $wp_filter[ $hook ] );
			}
		}
		try {
			call_user_func( $run );
		} finally {
			foreach ( self::$held as $hook => $callbacks ) {
				$wp_filter[ $hook ] = $callbacks; // phpcs:ignore WordPress.WP.GlobalVariablesOverride.Prohibited -- the callbacks taken off above go back.
			}
			self::$held = array();
		}
	}

	/**
	 * What the filters hide: updates of plugins, themes and WordPress that are stored but missing
	 * after reading, and the plugins and themes that hook into reading. An update a plugin hides
	 * for itself is left out: plugins do that for a namesake in the directory.
	 *
	 * @return array hidden: [kind, name, version], by: names, age: seconds since the last check.
	 */
	public static function report() {
		$by     = self::hookers();
		$hidden = array();

		$stored   = self::stored( 'update_plugins' );
		$filtered = get_site_transient( 'update_plugins' );
		if ( $stored && isset( $stored->response ) && is_array( $stored->response ) ) {
			$installed = get_plugins();
			foreach ( $stored->response as $file => $offer ) {
				if ( ! isset( $installed[ $file ], $offer->new_version ) || isset( $filtered->response[ $file ] ) ) {
					continue;
				}
				if ( version_compare( (string) $offer->new_version, (string) $installed[ $file ]['Version'], '<=' ) ) {
					continue;
				}
				$slug = LHC_Inventory::slug_of( $file );
				if ( isset( $by[ 'plugin:' . $slug ] ) ) {
					continue;
				}
				$hidden[] = array(
					'kind'    => 'plugin',
					'name'    => wp_strip_all_tags( $installed[ $file ]['Name'] ),
					'version' => (string) $offer->new_version,
				);
			}
		}

		$stored   = self::stored( 'update_themes' );
		$filtered = get_site_transient( 'update_themes' );
		if ( $stored && isset( $stored->response ) && is_array( $stored->response ) ) {
			foreach ( $stored->response as $slug => $offer ) {
				$theme = wp_get_theme( (string) $slug );
				if ( ! $theme->exists() || ! isset( $offer['new_version'] ) || isset( $filtered->response[ $slug ] ) || isset( $by[ 'theme:' . $slug ] ) ) {
					continue;
				}
				if ( version_compare( (string) $offer['new_version'], (string) $theme->get( 'Version' ), '<=' ) ) {
					continue;
				}
				$hidden[] = array(
					'kind'    => 'theme',
					'name'    => wp_strip_all_tags( $theme->get( 'Name' ) ),
					'version' => (string) $offer['new_version'],
				);
			}
		}

		$stored   = self::core_offer( self::stored( 'update_core' ) );
		$filtered = self::core_offer( get_site_transient( 'update_core' ) );
		if ( '' !== $stored && '' === $filtered ) {
			$hidden[] = array(
				'kind'    => 'core',
				'name'    => 'WordPress',
				'version' => $stored,
			);
		}

		$names = array();
		foreach ( $by as $owner ) {
			$names[] = $owner;
		}
		sort( $names );
		return array(
			'hidden' => array_slice( $hidden, 0, 50 ),
			'by'     => $hidden ? array_slice( array_values( array_unique( $names ) ), 0, 10 ) : array(),
			'age'    => self::age(),
		);
	}

	/**
	 * The newer WordPress version a set of update data offers.
	 *
	 * @param mixed $core Update data of WordPress.
	 * @return string
	 */
	private static function core_offer( $core ) {
		if ( ! isset( $core->updates ) || ! is_array( $core->updates ) ) {
			return '';
		}
		foreach ( $core->updates as $offer ) {
			if ( isset( $offer->response, $offer->current ) && 'upgrade' === $offer->response && version_compare( $offer->current, get_bloginfo( 'version' ), '>' ) ) {
				return (string) $offer->current;
			}
		}
		return '';
	}

	/**
	 * The plugins and themes that hook into reading the update data, by owner id.
	 *
	 * @return array<string,string> owner id => name.
	 */
	private static function hookers() {
		global $wp_filter;
		$out = array();
		foreach ( self::KINDS as $kind ) {
			foreach ( array( 'pre_site_transient_' . $kind, 'site_transient_' . $kind ) as $hook ) {
				if ( ! isset( $wp_filter[ $hook ] ) || ! is_object( $wp_filter[ $hook ] ) ) {
					continue;
				}
				foreach ( (array) $wp_filter[ $hook ]->callbacks as $callbacks ) {
					foreach ( (array) $callbacks as $entry ) {
						$owner = isset( $entry['function'] ) ? LHC_Rest_Map::owner_of( $entry['function'] ) : null;
						if ( ! $owner || 'core' === $owner[1] || 'plugin:lighthouse-connector' === $owner[0] ) {
							continue;
						}
						$out[ $owner[0] ] = (string) $owner[2];
					}
				}
			}
		}
		return $out;
	}
}
