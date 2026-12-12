<?php
/**
 * Who uses the REST API of the site: the routes every plugin, theme and WordPress itself registers,
 * and which of them are open to visitors.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Reads the registered routes and maps each one to its owner by the file its callback lives in.
 */
class LHC_Rest_Map {

	const TRANSIENT = 'lhc_rest_map';
	const TTL       = 3600;

	/**
	 * Namespaces WordPress itself registers.
	 */
	const CORE = array( 'wp/v2', 'wp-site-health/v1', 'wp-block-editor/v1', 'oembed/1.0', 'wp/v2/', 'batch/v1' );

	/**
	 * The map: one entry per owner with its namespaces and route counts.
	 *
	 * @param bool $fresh Whether to read the routes again instead of the cached map.
	 * @return array[] owner, kind (core|plugin|mu-plugin|theme|other), name, namespaces, routes, public.
	 */
	public static function owners( $fresh = false ) {
		$cached = $fresh ? false : get_transient( self::TRANSIENT );
		if ( is_array( $cached ) ) {
			return $cached;
		}
		if ( ! function_exists( 'rest_get_server' ) ) {
			return array();
		}
		$server = rest_get_server();
		$map    = array();
		foreach ( $server->get_routes() as $route => $handlers ) {
			$namespace = self::namespace_of( $route );
			// The index of a namespace belongs to WordPress, whoever registered the namespace.
			if ( '' === $namespace || trim( $route, '/' ) === $namespace ) {
				continue;
			}
			foreach ( (array) $handlers as $handler ) {
				if ( ! is_array( $handler ) ) {
					continue;
				}
				$owner = self::owner_of( isset( $handler['callback'] ) ? $handler['callback'] : null );
				if ( null === $owner && isset( $handler['permission_callback'] ) ) {
					$owner = self::owner_of( $handler['permission_callback'] );
				}
				if ( null === $owner ) {
					$owner = in_array( $namespace, self::CORE, true ) ? array( 'core', 'core', 'WordPress' ) : array( 'other', 'other', $namespace );
				}
				list( $id, $kind, $name ) = $owner;
				if ( ! isset( $map[ $id ] ) ) {
					$map[ $id ] = array(
						'owner'      => $id,
						'kind'       => $kind,
						'name'       => $name,
						'namespaces' => array(),
						'routes'     => 0,
						'public'     => 0,
					);
				}
				++$map[ $id ]['routes'];
				if ( ! in_array( $namespace, $map[ $id ]['namespaces'], true ) ) {
					$map[ $id ]['namespaces'][] = $namespace;
				}
				if ( self::is_public( $handler ) ) {
					++$map[ $id ]['public'];
				}
			}
		}
		unset( $map[ 'plugin:' . basename( dirname( LHC_FILE ) ) ] );
		$map = array_values( $map );
		usort(
			$map,
			function ( $a, $b ) {
				return strcmp( $a['kind'] . $a['name'], $b['kind'] . $b['name'] );
			}
		);
		set_transient( self::TRANSIENT, $map, self::TTL );
		return $map;
	}

	/**
	 * The map as the report carries it.
	 *
	 * @return array[]
	 */
	public static function for_report() {
		return self::owners();
	}

	/**
	 * Forgets the cached map, for instance after plugins changed.
	 */
	public static function forget() {
		delete_transient( self::TRANSIENT );
	}

	/**
	 * The namespaces of plugins and themes as choices, with the name of their owner.
	 *
	 * @return array<string,string> namespace => label.
	 */
	public static function namespace_options() {
		$names = array();
		foreach ( self::owners() as $owner ) {
			if ( 'core' === $owner['kind'] ) {
				continue;
			}
			foreach ( $owner['namespaces'] as $namespace ) {
				$names[ $namespace ][] = $owner['name'];
			}
		}
		ksort( $names );
		$options = array();
		foreach ( $names as $namespace => $owners ) {
			$options[ $namespace ] = $namespace . ' – ' . implode( ', ', $owners );
		}
		return $options;
	}

	/**
	 * The namespace of a route: its first segment, or two for the versioned ones of WordPress.
	 *
	 * @param string $route Route.
	 * @return string
	 */
	public static function namespace_of( $route ) {
		$parts = explode( '/', trim( (string) $route, '/' ) );
		if ( '' === $parts[0] ) {
			return '';
		}
		if ( count( $parts ) >= 2 && preg_match( '/^v\d+(\.\d+)?$/', $parts[1] ) ) {
			return $parts[0] . '/' . $parts[1];
		}
		if ( count( $parts ) >= 2 && preg_match( '/^\d+\.\d+$/', $parts[1] ) ) {
			return $parts[0] . '/' . $parts[1];
		}
		return $parts[0];
	}

	/**
	 * Whether a handler answers visitors without any permission check.
	 *
	 * @param array $handler Handler of a route.
	 * @return bool
	 */
	private static function is_public( array $handler ) {
		if ( ! isset( $handler['permission_callback'] ) || null === $handler['permission_callback'] ) {
			return true;
		}
		$callback = $handler['permission_callback'];
		return '__return_true' === $callback || ( is_array( $callback ) && isset( $callback[1] ) && '__return_true' === $callback[1] );
	}

	/**
	 * The owner of a callback by the file it is defined in.
	 *
	 * @param mixed $callback Callback.
	 * @return array|null id, kind, name.
	 */
	public static function owner_of( $callback ) {
		$file = self::file_of( $callback );
		if ( '' === $file ) {
			return null;
		}
		$file    = wp_normalize_path( $file );
		$plugins = trailingslashit( wp_normalize_path( WP_PLUGIN_DIR ) );
		$mu      = trailingslashit( wp_normalize_path( WPMU_PLUGIN_DIR ) );
		$themes  = trailingslashit( wp_normalize_path( get_theme_root() ) );
		if ( 0 === strpos( $file, $plugins ) ) {
			$rel  = substr( $file, strlen( $plugins ) );
			$slug = false === strpos( $rel, '/' ) ? preg_replace( '/\.php$/', '', $rel ) : strstr( $rel, '/', true );
			return array( 'plugin:' . $slug, 'plugin', self::plugin_name( $slug ) );
		}
		if ( 0 === strpos( $file, $mu ) ) {
			$rel  = substr( $file, strlen( $mu ) );
			$slug = false === strpos( $rel, '/' ) ? preg_replace( '/\.php$/', '', $rel ) : strstr( $rel, '/', true );
			return array( 'mu-plugin:' . $slug, 'mu-plugin', $slug );
		}
		if ( 0 === strpos( $file, $themes ) ) {
			$slug  = strstr( substr( $file, strlen( $themes ) ), '/', true );
			$theme = wp_get_theme( (string) $slug );
			return array( 'theme:' . $slug, 'theme', $theme->exists() ? $theme->get( 'Name' ) : (string) $slug );
		}
		$root = trailingslashit( wp_normalize_path( ABSPATH ) );
		if ( 0 === strpos( $file, $root . 'wp-includes/' ) || 0 === strpos( $file, $root . 'wp-admin/' ) ) {
			return array( 'core', 'core', 'WordPress' );
		}
		return null;
	}

	/**
	 * The file a callback is defined in, or an empty string.
	 *
	 * @param mixed $callback Callback.
	 * @return string
	 */
	private static function file_of( $callback ) {
		try {
			if ( $callback instanceof Closure ) {
				$ref = new ReflectionFunction( $callback );
				return (string) $ref->getFileName();
			}
			if ( is_string( $callback ) ) {
				if ( false !== strpos( $callback, '::' ) ) {
					list( $class, $method ) = explode( '::', $callback, 2 );
					$ref                    = new ReflectionMethod( $class, $method );
					return (string) $ref->getFileName();
				}
				if ( function_exists( $callback ) ) {
					$ref = new ReflectionFunction( $callback );
					return $ref->isInternal() ? '' : (string) $ref->getFileName();
				}
				return '';
			}
			if ( is_array( $callback ) && 2 === count( $callback ) ) {
				$ref = new ReflectionMethod( $callback[0], (string) $callback[1] );
				return (string) $ref->getFileName();
			}
			if ( is_object( $callback ) && method_exists( $callback, '__invoke' ) ) {
				$ref = new ReflectionMethod( $callback, '__invoke' );
				return (string) $ref->getFileName();
			}
		} catch ( Throwable $e ) {
			return '';
		}
		return '';
	}

	/**
	 * The name of a plugin by its folder.
	 *
	 * @param string $slug Folder or file name.
	 * @return string
	 */
	private static function plugin_name( $slug ) {
		if ( ! function_exists( 'get_plugins' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		foreach ( get_plugins() as $file => $data ) {
			$folder = false === strpos( $file, '/' ) ? preg_replace( '/\.php$/', '', $file ) : strstr( $file, '/', true );
			if ( $folder === $slug ) {
				return (string) $data['Name'];
			}
		}
		return (string) $slug;
	}
}
