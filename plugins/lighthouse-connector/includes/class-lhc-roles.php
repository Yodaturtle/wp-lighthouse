<?php
/**
 * Roles and capabilities of the site, edited from Lighthouse.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Reads the roles with their capabilities and a grouped catalogue of all capabilities known on
 * the site, and changes roles and capabilities. Runs only inside a verified command of the paired
 * Lighthouse instance with the capability "users". The role "administrator" keeps every
 * capability it has and cannot be deleted, so Lighthouse never locks itself and the administrators
 * out; the default role for new users cannot be deleted either.
 */
class LHC_Roles {

	// Capabilities created through Lighthouse; they are kept in the roles, this list only marks them.
	const OPTION = 'lhc_custom_caps';

	const ADMIN = 'administrator';

	const MAX_CAPS = 3000;

	/**
	 * Core capabilities in groups, in the order WordPress documents them.
	 *
	 * @return array<string,string[]>
	 */
	public static function core_groups() {
		return array(
			'general'    => array( 'edit_dashboard', 'edit_files', 'export', 'import', 'manage_links', 'manage_options', 'moderate_comments', 'read', 'unfiltered_html', 'unfiltered_upload', 'update_core', 'install_languages', 'update_languages', 'view_site_health_checks' ),
			'themes'     => array( 'delete_themes', 'edit_theme_options', 'edit_themes', 'install_themes', 'switch_themes', 'update_themes', 'resume_themes' ),
			'posts'      => array( 'delete_others_posts', 'delete_posts', 'delete_private_posts', 'delete_published_posts', 'edit_others_posts', 'edit_posts', 'edit_private_posts', 'edit_published_posts', 'manage_categories', 'publish_posts', 'read_private_posts', 'upload_files' ),
			'pages'      => array( 'delete_others_pages', 'delete_pages', 'delete_private_pages', 'delete_published_pages', 'edit_others_pages', 'edit_pages', 'edit_private_pages', 'edit_published_pages', 'publish_pages', 'read_private_pages' ),
			'plugins'    => array( 'activate_plugins', 'delete_plugins', 'edit_plugins', 'install_plugins', 'update_plugins', 'resume_plugins' ),
			'users'      => array( 'create_users', 'delete_users', 'edit_users', 'list_users', 'promote_users', 'remove_users' ),
			'deprecated' => array( 'level_0', 'level_1', 'level_2', 'level_3', 'level_4', 'level_5', 'level_6', 'level_7', 'level_8', 'level_9', 'level_10' ),
		);
	}

	/**
	 * All core capabilities.
	 *
	 * @return string[]
	 */
	private static function core_caps() {
		return array_merge( ...array_values( self::core_groups() ) );
	}

	/**
	 * The installed plugins by the forms their folder name takes inside a capability name: with
	 * underscores and written as one word. Longest first, so the closest name wins.
	 *
	 * @return array<string,string> Needle => name of the plugin.
	 */
	private static function plugin_names() {
		static $names = null;
		if ( null !== $names ) {
			return $names;
		}
		$names = array();
		if ( ! function_exists( 'get_plugins' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		foreach ( get_plugins() as $file => $data ) {
			$slug = strtolower( false !== strpos( $file, '/' ) ? dirname( $file ) : basename( $file, '.php' ) );
			$name = isset( $data['Name'] ) ? wp_strip_all_tags( (string) $data['Name'] ) : '';
			foreach ( array( str_replace( '-', '_', $slug ), str_replace( array( '-', '_' ), '', $slug ) ) as $needle ) {
				if ( strlen( $needle ) >= 5 && ! isset( $names[ $needle ] ) ) {
					$names[ $needle ] = '' !== $name ? $name : $slug;
				}
			}
		}
		uksort(
			$names,
			static function ( $a, $b ) {
				return strlen( $b ) - strlen( $a );
			}
		);
		return $names;
	}

	// Leading words that name an action, never a plugin.
	const VERBS = array( 'edit', 'delete', 'read', 'publish', 'manage', 'view', 'create', 'assign', 'upload', 'list', 'install', 'update', 'activate', 'switch', 'export', 'import', 'moderate', 'promote', 'remove', 'access', 'add', 'use', 'see', 'show', 'level', 'unfiltered', 'resume', 'copy' );

	/**
	 * Capabilities created through Lighthouse.
	 *
	 * @return string[]
	 */
	private static function custom_caps() {
		$list = get_option( self::OPTION, array() );
		return is_array( $list ) ? array_values( array_filter( array_map( 'strval', $list ), array( __CLASS__, 'valid_cap' ) ) ) : array();
	}

	/**
	 * Whether a text may be a capability name.
	 *
	 * @param mixed $cap Name.
	 * @return bool
	 */
	public static function valid_cap( $cap ) {
		return is_string( $cap ) && (bool) preg_match( '/^[\p{L}\p{N}_\-\.: ]{1,120}$/u', $cap ) && trim( $cap ) === $cap;
	}

	/**
	 * Primitive capabilities of the post types with a backend screen that WordPress does not bring.
	 *
	 * @return array<string,array> Name of the post type => array( label, capabilities ).
	 */
	private static function type_caps() {
		$out = array();
		foreach ( get_post_types(
			array(
				'show_ui'  => true,
				'_builtin' => false,
			),
			'objects'
		) as $name => $type ) {
			$caps = array();
			foreach ( (array) $type->cap as $meta => $cap ) {
				// The meta capabilities are mapped by WordPress and are no capabilities of a role.
				if ( in_array( $meta, array( 'edit_post', 'read_post', 'delete_post' ), true ) || ! self::valid_cap( $cap ) ) {
					continue;
				}
				$caps[ $cap ] = true;
			}
			if ( $caps ) {
				$label        = isset( $type->labels->name ) ? wp_strip_all_tags( (string) $type->labels->name ) : (string) $name;
				$out[ $name ] = array( '' !== $label ? $label : (string) $name, array_keys( $caps ) );
			}
		}
		return $out;
	}

	/**
	 * Name of the installed plugin whose folder name stands as a word in a capability, or an
	 * empty string.
	 *
	 * @param string $cap Capability.
	 * @return string
	 */
	private static function plugin_of( $cap ) {
		$lower = strtolower( $cap );
		foreach ( self::plugin_names() as $needle => $name ) {
			if ( preg_match( '/(^|[_\\-])' . preg_quote( $needle, '/' ) . '($|[_\\-])/', $lower ) ) {
				return $name;
			}
		}
		return '';
	}

	/**
	 * Roles as stored, with the number of users per role. The technical users of Lighthouse are
	 * not counted; they are managed in the connector only.
	 *
	 * @return array
	 */
	private static function role_rows() {
		$counts = count_users();
		$counts = isset( $counts['avail_roles'] ) ? $counts['avail_roles'] : array();
		$tech   = 0;
		foreach ( LHC_Tech_User::ids() as $id ) {
			$user = get_userdata( $id );
			if ( $user && in_array( self::ADMIN, (array) $user->roles, true ) ) {
				++$tech;
			}
		}
		$default = (string) get_option( 'default_role' );
		$rows    = array();
		foreach ( wp_roles()->roles as $key => $role ) {
			$granted = array();
			$denied  = array();
			foreach ( (array) $role['capabilities'] as $cap => $on ) {
				if ( ! self::valid_cap( (string) $cap ) ) {
					continue;
				}
				if ( $on ) {
					$granted[] = (string) $cap;
				} else {
					$denied[] = (string) $cap;
				}
			}
			sort( $granted );
			$users  = isset( $counts[ $key ] ) ? (int) $counts[ $key ] : 0;
			$rows[] = array(
				'key'       => (string) $key,
				'name'      => translate_user_role( (string) $role['name'] ),
				'raw_name'  => (string) $role['name'],
				'caps'      => $granted,
				'denied'    => $denied,
				'users'     => self::ADMIN === $key ? max( 0, $users - $tech ) : $users,
				'protected' => self::ADMIN === $key,
				'default'   => $default === $key,
			);
		}
		return $rows;
	}

	/**
	 * Roles, capabilities and their groups.
	 *
	 * @return array
	 */
	public static function describe() {
		$roles  = self::role_rows();
		$core   = self::core_caps();
		$types  = self::type_caps();
		$custom = self::custom_caps();

		// The catalogue: core capabilities, those of all roles, of the post types and the own ones.
		$all = array_fill_keys( $core, true );
		foreach ( $roles as $role ) {
			foreach ( array_merge( $role['caps'], $role['denied'] ) as $cap ) {
				$all[ $cap ] = true;
			}
		}
		$type_of = array();
		foreach ( $types as $name => $type ) {
			foreach ( $type[1] as $cap ) {
				$all[ $cap ]       = true;
				$type_of[ $cap ][] = $name;
			}
		}
		foreach ( $custom as $cap ) {
			$all[ $cap ] = true;
		}
		$all = array_slice( array_keys( $all ), 0, self::MAX_CAPS );
		natcasesort( $all );
		$all = array_values( $all );

		$groups = array(
			array(
				'key'    => 'core',
				'parent' => '',
				'label'  => 'Core',
				'caps'   => $core,
			),
		);
		foreach ( self::core_groups() as $key => $caps ) {
			$groups[] = array(
				'key'    => 'core.' . $key,
				'parent' => 'core',
				'label'  => ucfirst( $key ),
				'caps'   => $caps,
			);
		}
		$type_caps = array();
		$children  = array();
		foreach ( $types as $name => $type ) {
			$type_caps  = array_merge( $type_caps, $type[1] );
			$children[] = array(
				'key'    => 'type.' . $name,
				'parent' => 'types',
				'label'  => $type[0],
				'caps'   => $type[1],
			);
		}
		if ( $children ) {
			$groups[] = array(
				'key'    => 'types',
				'parent' => '',
				'label'  => 'Custom post types',
				'caps'   => array_values( array_unique( $type_caps ) ),
			);
			$groups   = array_merge( $groups, $children );
		}

		// Everything outside the core, by installed plugin as far as the name tells.
		$rest = array_values( array_diff( $all, $core ) );
		$by   = array();
		$open = array();
		foreach ( $rest as $cap ) {
			$plugin = self::plugin_of( $cap );
			if ( '' !== $plugin ) {
				$by[ $plugin ][] = $cap;
			} else {
				$open[] = $cap;
			}
		}
		// Names that belong to no installed plugin and share their first word form a group of their own.
		$words = array();
		foreach ( $open as $cap ) {
			$word = strtolower( (string) preg_split( '/[_\-\s]/', $cap )[0] );
			if ( strlen( $word ) > 2 && ! in_array( $word, self::VERBS, true ) ) {
				$words[ $word ][] = $cap;
			}
		}
		$other = array();
		foreach ( $open as $cap ) {
			$word = strtolower( (string) preg_split( '/[_\-\s]/', $cap )[0] );
			if ( isset( $words[ $word ] ) && count( $words[ $word ] ) > 1 ) {
				$by[ ucfirst( $word ) ][] = $cap;
			} else {
				$other[] = $cap;
			}
		}
		ksort( $by, SORT_NATURAL | SORT_FLAG_CASE );
		if ( $rest ) {
			$groups[] = array(
				'key'    => 'custom',
				'parent' => '',
				'label'  => 'Custom capabilities',
				'caps'   => $rest,
			);
			foreach ( $by as $name => $caps ) {
				$groups[] = array(
					'key'    => 'custom.' . sanitize_key( $name ),
					'parent' => 'custom',
					'label'  => (string) $name,
					'caps'   => $caps,
				);
			}
			if ( $other ) {
				$groups[] = array(
					'key'    => 'custom.other',
					'parent' => 'custom',
					'label'  => 'Other',
					'caps'   => $other,
				);
			}
		}

		$caps = array();
		foreach ( $all as $cap ) {
			$is_core = in_array( $cap, $core, true );
			$caps[]  = array(
				'cap'       => $cap,
				'core'      => $is_core,
				'custom'    => in_array( $cap, $custom, true ),
				'types'     => isset( $type_of[ $cap ] ) ? $type_of[ $cap ] : array(),
				// Core capabilities and those a post type needs are never removed.
				'removable' => ! $is_core && ! isset( $type_of[ $cap ] ),
			);
		}

		return array(
			'roles'        => $roles,
			'caps'         => $caps,
			'groups'       => $groups,
			'default_role' => (string) get_option( 'default_role' ),
		);
	}

	/**
	 * The stored roles, read fresh from the database.
	 *
	 * @return array
	 */
	private static function stored() {
		$roles = get_option( wp_roles()->role_key, array() );
		return is_array( $roles ) ? $roles : array();
	}

	/**
	 * Saves the roles in one write and loads them again.
	 *
	 * @param array $roles Roles.
	 */
	private static function store( array $roles ) {
		update_option( wp_roles()->role_key, $roles );
		wp_roles()->for_site();
	}

	/**
	 * Capability names of a request, checked.
	 *
	 * @param array  $args Arguments.
	 * @param string $key  Name of the list.
	 * @return string[]|WP_Error
	 */
	private static function cap_list( array $args, $key ) {
		$raw = isset( $args[ $key ] ) ? $args[ $key ] : array();
		if ( ! is_array( $raw ) || count( $raw ) > self::MAX_CAPS ) {
			return new WP_Error( 'lhc_args', __( 'The list of capabilities is not valid.', 'lighthouse-connector' ) );
		}
		$out = array();
		foreach ( $raw as $cap ) {
			if ( ! self::valid_cap( $cap ) ) {
				return new WP_Error( 'lhc_args', __( 'The list of capabilities is not valid.', 'lighthouse-connector' ) );
			}
			$out[ $cap ] = true;
		}
		return array_keys( $out );
	}

	/**
	 * Display name of a request, checked.
	 *
	 * @param array $args Arguments.
	 * @return string|null|WP_Error Null when no name was given.
	 */
	private static function name_arg( array $args ) {
		if ( ! isset( $args['name'] ) ) {
			return null;
		}
		$name = is_string( $args['name'] ) ? trim( wp_strip_all_tags( $args['name'] ) ) : '';
		if ( '' === $name || strlen( $name ) > 80 ) {
			return new WP_Error( 'lhc_args', __( 'The name of the role is missing or too long.', 'lighthouse-connector' ) );
		}
		return $name;
	}

	/**
	 * Result of a change: what changed and the new state.
	 *
	 * @param string $message Message.
	 * @param array  $changes What changed.
	 * @return array
	 */
	private static function done( $message, array $changes ) {
		return array(
			'message' => $message,
			'changes' => $changes,
			'data'    => self::describe(),
		);
	}

	/**
	 * Renames a role and sets its capabilities.
	 *
	 * @param array $args Arguments: role, optionally name, add, remove.
	 * @return array|WP_Error
	 */
	public static function save( array $args ) {
		$key   = isset( $args['role'] ) && is_string( $args['role'] ) ? $args['role'] : '';
		$roles = self::stored();
		if ( ! isset( $roles[ $key ] ) ) {
			return new WP_Error( 'lhc_missing', __( 'The role no longer exists on the site.', 'lighthouse-connector' ) );
		}
		$name   = self::name_arg( $args );
		$add    = self::cap_list( $args, 'add' );
		$remove = self::cap_list( $args, 'remove' );
		foreach ( array( $name, $add, $remove ) as $checked ) {
			if ( is_wp_error( $checked ) ) {
				return $checked;
			}
		}
		if ( self::ADMIN === $key && $remove ) {
			return new WP_Error( 'lhc_protected', __( 'The role “Administrator” keeps all of its capabilities.', 'lighthouse-connector' ) );
		}
		// Only capabilities the site knows can be granted; new ones are created on their own.
		$known = wp_list_pluck( self::describe()['caps'], 'cap' );
		$new   = array_values( array_diff( $add, $known ) );
		if ( $new ) {
			return new WP_Error( 'lhc_args', sprintf( __( 'Unknown capability: %s', 'lighthouse-connector' ), implode( ', ', array_slice( $new, 0, 5 ) ) ) );
		}

		$caps    = (array) $roles[ $key ]['capabilities'];
		$added   = array();
		$removed = array();
		foreach ( $add as $cap ) {
			if ( empty( $caps[ $cap ] ) ) {
				$caps[ $cap ] = true;
				$added[]      = $cap;
			}
		}
		foreach ( $remove as $cap ) {
			if ( array_key_exists( $cap, $caps ) ) {
				if ( $caps[ $cap ] ) {
					$removed[] = $cap;
				}
				unset( $caps[ $cap ] );
			}
		}
		$before = (string) $roles[ $key ]['name'];
		$after  = null === $name ? $before : $name;
		if ( ! $added && ! $removed && $before === $after ) {
			return self::done( __( 'Nothing changed.', 'lighthouse-connector' ), array( 'role' => $key ) );
		}
		$roles[ $key ]['capabilities'] = $caps;
		$roles[ $key ]['name']         = $after;
		self::store( $roles );
		return self::done(
			__( 'Role saved.', 'lighthouse-connector' ),
			array(
				'role'        => $key,
				'name_before' => $before,
				'name_after'  => $after,
				'added'       => $added,
				'removed'     => $removed,
			)
		);
	}

	/**
	 * Creates a role, empty or as a copy of another one.
	 *
	 * @param array $args Arguments: key, name, optionally copy_from.
	 * @return array|WP_Error
	 */
	public static function create( array $args ) {
		$name = self::name_arg( $args );
		if ( null === $name ) {
			$name = new WP_Error( 'lhc_args', __( 'The name of the role is missing or too long.', 'lighthouse-connector' ) );
		}
		if ( is_wp_error( $name ) ) {
			return $name;
		}
		$key = isset( $args['key'] ) && is_string( $args['key'] ) && '' !== $args['key'] ? $args['key'] : sanitize_key( str_replace( ' ', '_', remove_accents( $name ) ) );
		if ( ! preg_match( '/^[a-z0-9_\-]{1,40}$/', $key ) ) {
			return new WP_Error( 'lhc_args', __( 'The key of the role may contain lower-case letters, digits, “_” and “-” only (at most 40).', 'lighthouse-connector' ) );
		}
		$roles = self::stored();
		if ( isset( $roles[ $key ] ) ) {
			return new WP_Error( 'lhc_exists', __( 'A role with this key already exists.', 'lighthouse-connector' ) );
		}
		$caps = array();
		$from = isset( $args['copy_from'] ) && is_string( $args['copy_from'] ) ? $args['copy_from'] : '';
		if ( '' !== $from ) {
			if ( ! isset( $roles[ $from ] ) ) {
				return new WP_Error( 'lhc_missing', __( 'The role to copy no longer exists on the site.', 'lighthouse-connector' ) );
			}
			$caps = (array) $roles[ $from ]['capabilities'];
		}
		$roles[ $key ] = array(
			'name'         => $name,
			'capabilities' => $caps,
		);
		self::store( $roles );
		return self::done(
			__( 'Role created.', 'lighthouse-connector' ),
			array(
				'role'       => $key,
				'name_after' => $name,
				'copy_from'  => $from,
				'added'      => array_keys( array_filter( $caps ) ),
			)
		);
	}

	/**
	 * Deletes a role. Users that had it get the replacement unless another role remains to them.
	 *
	 * @param array $args Arguments: role, replacement.
	 * @return array|WP_Error
	 */
	public static function delete( array $args ) {
		$key   = isset( $args['role'] ) && is_string( $args['role'] ) ? $args['role'] : '';
		$roles = self::stored();
		if ( ! isset( $roles[ $key ] ) ) {
			return new WP_Error( 'lhc_missing', __( 'The role no longer exists on the site.', 'lighthouse-connector' ) );
		}
		if ( self::ADMIN === $key ) {
			return new WP_Error( 'lhc_protected', __( 'The role “Administrator” cannot be deleted.', 'lighthouse-connector' ) );
		}
		if ( (string) get_option( 'default_role' ) === $key ) {
			return new WP_Error( 'lhc_protected', __( 'This is the default role for new users. Choose another one in the general settings first.', 'lighthouse-connector' ) );
		}
		$users       = get_users(
			array(
				'role'   => $key,
				'fields' => 'all',
			)
		);
		$replacement = isset( $args['replacement'] ) && is_string( $args['replacement'] ) ? $args['replacement'] : '';
		if ( $users && ( '' === $replacement || $replacement === $key || ! isset( $roles[ $replacement ] ) ) ) {
			return new WP_Error( 'lhc_args', __( 'Users have this role. Choose a role they get instead.', 'lighthouse-connector' ) );
		}
		$moved = 0;
		foreach ( $users as $user ) {
			$user->remove_role( $key );
			if ( ! $user->roles ) {
				$user->add_role( $replacement );
				++$moved;
			}
		}
		$before = $roles[ $key ];
		$roles  = self::stored();
		unset( $roles[ $key ] );
		self::store( $roles );
		return self::done(
			__( 'Role deleted.', 'lighthouse-connector' ),
			array(
				'role'        => $key,
				'name_before' => (string) $before['name'],
				'removed'     => array_keys( array_filter( (array) $before['capabilities'] ) ),
				'replacement' => $users ? $replacement : '',
				'users'       => count( $users ),
				'moved'       => $moved,
			)
		);
	}

	/**
	 * Creates a capability. It is granted to the administrators, which is how WordPress knows it.
	 *
	 * @param array $args Arguments: cap.
	 * @return array|WP_Error
	 */
	public static function cap_add( array $args ) {
		$cap = isset( $args['cap'] ) ? $args['cap'] : '';
		if ( ! self::valid_cap( $cap ) || ! preg_match( '/^[a-z0-9_\-]{2,60}$/', $cap ) ) {
			return new WP_Error( 'lhc_args', __( 'A capability name may contain lower-case letters, digits, “_” and “-” only (2 to 60).', 'lighthouse-connector' ) );
		}
		if ( in_array( $cap, wp_list_pluck( self::describe()['caps'], 'cap' ), true ) ) {
			return new WP_Error( 'lhc_exists', __( 'This capability already exists.', 'lighthouse-connector' ) );
		}
		$roles = self::stored();
		if ( isset( $roles[ self::ADMIN ] ) ) {
			$roles[ self::ADMIN ]['capabilities'][ $cap ] = true;
			self::store( $roles );
		}
		$custom   = self::custom_caps();
		$custom[] = $cap;
		update_option( self::OPTION, array_values( array_unique( $custom ) ), false );
		return self::done(
			__( 'Capability created.', 'lighthouse-connector' ),
			array(
				'cap'   => $cap,
				'roles' => isset( $roles[ self::ADMIN ] ) ? array( self::ADMIN ) : array(),
			)
		);
	}

	/**
	 * Removes one or several capabilities from all roles. Core capabilities and those of post types
	 * stay; when one of the list may not be removed, nothing changes.
	 *
	 * @param array $args Arguments: cap, or caps for several.
	 * @return array|WP_Error
	 */
	public static function cap_remove( array $args ) {
		$list = isset( $args['caps'] ) ? self::cap_list( $args, 'caps' ) : array( isset( $args['cap'] ) && is_string( $args['cap'] ) ? $args['cap'] : '' );
		if ( is_wp_error( $list ) ) {
			return $list;
		}
		if ( ! $list ) {
			return new WP_Error( 'lhc_args', __( 'The list of capabilities is not valid.', 'lighthouse-connector' ) );
		}
		$known = array_column( self::describe()['caps'], null, 'cap' );
		foreach ( $list as $cap ) {
			if ( ! isset( $known[ $cap ] ) ) {
				return new WP_Error( 'lhc_missing', __( 'This capability does not exist on the site.', 'lighthouse-connector' ) );
			}
			if ( ! $known[ $cap ]['removable'] ) {
				return new WP_Error( 'lhc_protected', $known[ $cap ]['core'] ? __( 'Capabilities of WordPress itself cannot be removed.', 'lighthouse-connector' ) : __( 'A post type needs this capability; it cannot be removed.', 'lighthouse-connector' ) );
			}
		}
		$roles = self::stored();
		$had   = array();
		foreach ( $roles as $key => $role ) {
			foreach ( $list as $cap ) {
				if ( array_key_exists( $cap, (array) $role['capabilities'] ) ) {
					if ( $role['capabilities'][ $cap ] ) {
						$had[ (string) $key ] = true;
					}
					unset( $roles[ $key ]['capabilities'][ $cap ] );
				}
			}
		}
		self::store( $roles );
		update_option( self::OPTION, array_values( array_diff( self::custom_caps(), $list ) ), false );
		return self::done(
			1 === count( $list ) ? __( 'Capability removed.', 'lighthouse-connector' ) : __( 'Capabilities removed.', 'lighthouse-connector' ),
			array(
				'cap'   => (string) $list[0],
				'caps'  => array_map( 'strval', $list ),
				'roles' => array_map( 'strval', array_keys( $had ) ),
			)
		);
	}
}
