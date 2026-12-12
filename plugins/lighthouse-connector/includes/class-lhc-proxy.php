<?php
/**
 * Trusted proxies: the real address of a visitor behind a reverse proxy.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Behind a reverse proxy WordPress sees the proxy as REMOTE_ADDR. With a list of trusted
 * proxies set from Lighthouse, the connector takes the visitor's address from X-Forwarded-For
 * once per request, before other plugins read it:
 * - only for requests that come from a proxy of the list; everybody else may write the header
 *   himself, so it is ignored then;
 * - the header is read from right to left, entries that are proxies of the list are skipped,
 *   the first valid address after them is the visitor;
 * - REMOTE_ADDR gets that address, the proxy stays in LHC_PROXY_ADDR;
 * - X-Forwarded-Proto: https from such a proxy sets HTTPS, so is_ssl() is right.
 * A small must-use file applies it before all regular plugins. Without a list nothing changes,
 * but a request that comes from a private address with X-Forwarded-For is noted (only the
 * proxy's address and the time), so Lighthouse can point out a missing entry.
 */
class LHC_Proxy {

	const OPTION = 'lhc_trusted_proxies';
	const SEEN   = 'lhc_proxy_seen';
	const LOADER = 'lighthouse-connector-proxy.php';
	const MAX    = 50;

	/**
	 * Whether this request was looked at already (must-use file and plugin both call apply()).
	 *
	 * @var bool
	 */
	private static $done = false;

	/**
	 * The list in effect for this request.
	 *
	 * @var string[]
	 */
	private static $list = array();

	/**
	 * Sets the visitor's address for this request.
	 */
	public static function apply() {
		if ( self::$done ) {
			return;
		}
		self::$done = true;
		if ( ( defined( 'LIGHTHOUSE_CONNECTOR_DISABLED' ) && LIGHTHOUSE_CONNECTOR_DISABLED ) || ( function_exists( 'is_multisite' ) && is_multisite() ) ) {
			return;
		}
		$list = self::entries();
		if ( $list ) {
			self::$list = $list;
			// Tells other plugins that REMOTE_ADDR already is the visitor's address.
			add_filter( 'lighthouse_trusted_proxies', array( __CLASS__, 'trusted' ) );
		}
		$remote    = isset( $_SERVER['REMOTE_ADDR'] ) ? trim( (string) $_SERVER['REMOTE_ADDR'] ) : '';
		$forwarded = isset( $_SERVER['HTTP_X_FORWARDED_FOR'] ) ? (string) $_SERVER['HTTP_X_FORWARDED_FOR'] : '';
		if ( '' === $remote || false === @inet_pton( $remote ) ) {
			return;
		}
		if ( $list && self::matches( $remote, $list ) ) {
			$client = self::resolve( $forwarded, $list );
			if ( null !== $client ) {
				$_SERVER['LHC_PROXY_ADDR'] = $remote;
				$_SERVER['REMOTE_ADDR']    = $client;
			}
			$proto = isset( $_SERVER['HTTP_X_FORWARDED_PROTO'] ) ? strtolower( trim( explode( ',', (string) $_SERVER['HTTP_X_FORWARDED_PROTO'] )[0] ) ) : '';
			if ( 'https' === $proto ) {
				$_SERVER['HTTPS'] = 'on';
			}
			return;
		}
		if ( '' !== trim( $forwarded ) && self::is_private( $remote ) ) {
			self::note( $remote );
		}
	}

	/**
	 * The list for the filter "lighthouse_trusted_proxies".
	 *
	 * @return string[]
	 */
	public static function trusted() {
		return self::$list;
	}

	/**
	 * The stored list.
	 *
	 * @return string[]
	 */
	public static function entries() {
		$list = get_option( self::OPTION, array() );
		return is_array( $list ) ? array_values( array_filter( array_map( 'strval', $list ), 'strlen' ) ) : array();
	}

	/**
	 * The visitor's address from X-Forwarded-For, or null when the header holds nothing usable.
	 *
	 * @param string   $header Header value.
	 * @param string[] $list   Trusted proxies.
	 * @return string|null
	 */
	public static function resolve( $header, array $list ) {
		$header = trim( (string) $header );
		if ( '' === $header || strlen( $header ) > 2000 ) {
			return null;
		}
		foreach ( array_reverse( explode( ',', $header ) ) as $part ) {
			$ip = self::plain( $part );
			if ( null === $ip ) {
				return null;
			}
			if ( ! self::matches( $ip, $list ) ) {
				return $ip;
			}
		}
		return null;
	}

	/**
	 * An address from a header entry without port and brackets, or null if it is none.
	 *
	 * @param string $part Entry.
	 * @return string|null
	 */
	private static function plain( $part ) {
		$part = trim( $part );
		if ( preg_match( '/^\[([0-9a-fA-F:.]+)\](:\d+)?$/', $part, $m ) ) {
			$part = $m[1];
		} elseif ( preg_match( '/^(\d{1,3}(?:\.\d{1,3}){3}):\d+$/', $part, $m ) ) {
			$part = $m[1];
		}
		$bin = @inet_pton( $part );
		return false === $bin ? null : inet_ntop( $bin );
	}

	/**
	 * Whether an address lies in one of the entries (single addresses or networks).
	 *
	 * @param string   $ip   Address.
	 * @param string[] $list Entries.
	 * @return bool
	 */
	public static function matches( $ip, array $list ) {
		$bin = @inet_pton( $ip );
		if ( false === $bin ) {
			return false;
		}
		foreach ( $list as $entry ) {
			$parts = explode( '/', $entry, 2 );
			$net   = @inet_pton( $parts[0] );
			if ( false === $net || strlen( $net ) !== strlen( $bin ) ) {
				continue;
			}
			$bits = isset( $parts[1] ) ? (int) $parts[1] : strlen( $bin ) * 8;
			if ( self::prefix_equal( $bin, $net, $bits ) ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Whether the first bits of two binary addresses are equal.
	 *
	 * @param string $a    Address.
	 * @param string $b    Address.
	 * @param int    $bits Number of bits.
	 * @return bool
	 */
	private static function prefix_equal( $a, $b, $bits ) {
		$bytes = intdiv( $bits, 8 );
		if ( substr( $a, 0, $bytes ) !== substr( $b, 0, $bytes ) ) {
			return false;
		}
		$rest = $bits % 8;
		if ( 0 === $rest ) {
			return true;
		}
		$mask = ( 0xff << ( 8 - $rest ) ) & 0xff;
		return ( ord( $a[ $bytes ] ) & $mask ) === ( ord( $b[ $bytes ] ) & $mask );
	}

	/**
	 * Whether an address belongs to a private, local or link-local network.
	 *
	 * @param string $ip Address.
	 * @return bool
	 */
	public static function is_private( $ip ) {
		return self::matches( $ip, array( '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '127.0.0.0/8', '169.254.0.0/16', '100.64.0.0/10', '::1', 'fc00::/7', 'fe80::/10' ) );
	}

	/**
	 * Checks entries and brings them into one form. Networks wider than /8 (IPv4) or /7 (IPv6)
	 * are refused: they would let nearly anybody pass an address of his choice.
	 *
	 * @param mixed $entries Entries.
	 * @return string[]|WP_Error
	 */
	public static function validate( $entries ) {
		$out = array();
		foreach ( (array) $entries as $entry ) {
			$entry = trim( (string) $entry );
			if ( '' === $entry ) {
				continue;
			}
			$parts = explode( '/', $entry, 2 );
			$bin   = @inet_pton( $parts[0] );
			if ( false === $bin ) {
				return new WP_Error( 'lhc_value', sprintf( __( '“%s” is neither an IP address nor a network.', 'lighthouse-connector' ), $entry ) );
			}
			$max  = strlen( $bin ) * 8;
			$norm = inet_ntop( $bin );
			if ( isset( $parts[1] ) ) {
				if ( ! preg_match( '/^\d{1,3}$/', $parts[1] ) || (int) $parts[1] > $max ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s”: The network size is invalid.', 'lighthouse-connector' ), $entry ) );
				}
				$bits = (int) $parts[1];
				if ( $bits < ( 4 === strlen( $bin ) ? 8 : 7 ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” is too broad; almost anyone could then claim any address.', 'lighthouse-connector' ), $entry ) );
				}
				if ( $bits < $max ) {
					$norm .= '/' . $bits;
				}
			}
			if ( ! in_array( $norm, $out, true ) ) {
				$out[] = $norm;
			}
		}
		if ( count( $out ) > self::MAX ) {
			return new WP_Error( 'lhc_value', sprintf( __( 'At most %d trusted proxies.', 'lighthouse-connector' ), self::MAX ) );
		}
		return $out;
	}

	/**
	 * Stores the list and puts the must-use file in place or removes it.
	 *
	 * @param string[] $list Checked entries.
	 */
	public static function save( array $list ) {
		update_option( self::OPTION, array_values( $list ), true );
		if ( $list ) {
			self::write_loader();
		} else {
			self::remove_loader();
		}
		// A noted proxy that is trusted now is no longer worth a hint.
		$seen = get_option( self::SEEN );
		if ( is_array( $seen ) && isset( $seen[0] ) && self::matches( (string) $seen[0], $list ) ) {
			delete_option( self::SEEN );
		}
	}

	/**
	 * Notes a proxy that is not trusted: its address and the time, at most once an hour.
	 *
	 * @param string $proxy Address of the proxy.
	 */
	private static function note( $proxy ) {
		$seen = get_option( self::SEEN );
		if ( is_array( $seen ) && isset( $seen[0], $seen[1] ) && $seen[0] === $proxy && (int) $seen[1] > time() - HOUR_IN_SECONDS ) {
			return;
		}
		update_option( self::SEEN, array( $proxy, time() ), true );
	}

	/**
	 * What the inventory reports: the list, whether the must-use file is there, and a proxy that
	 * was seen without being trusted within the last week.
	 *
	 * @return array
	 */
	public static function status() {
		$seen = get_option( self::SEEN );
		$out  = array(
			'trusted' => self::entries(),
			'loader'  => is_file( self::loader_path() ),
			'seen'    => null,
		);
		if ( is_array( $seen ) && isset( $seen[0], $seen[1] ) && (int) $seen[1] > time() - WEEK_IN_SECONDS && ! self::matches( (string) $seen[0], $out['trusted'] ) ) {
			$out['seen'] = array(
				'addr' => (string) $seen[0],
				'at'   => (int) $seen[1],
			);
		}
		return $out;
	}

	/**
	 * Path of the must-use file.
	 *
	 * @return string
	 */
	public static function loader_path() {
		return trailingslashit( defined( 'WPMU_PLUGIN_DIR' ) ? WPMU_PLUGIN_DIR : WP_CONTENT_DIR . '/mu-plugins' ) . self::LOADER;
	}

	/**
	 * Writes the must-use file that applies the list before all regular plugins. It does nothing
	 * while the connector is not active or no longer there.
	 */
	public static function write_loader() {
		$path = self::loader_path();
		$dir  = dirname( $path );
		if ( ! is_dir( $dir ) && ! wp_mkdir_p( $dir ) ) {
			return;
		}
		$class  = LHC_DIR . 'includes/class-lhc-proxy.php';
		$plugin = plugin_basename( LHC_FILE );
		$code   = "<?php\n/**\n * Plugin Name: WP Lighthouse Connector – visitor address\n * Description: Sets the visitor address behind trusted proxies before all other plugins. Created and removed by the WP Lighthouse Connector.\n */\n\n"
			. "if ( ! defined( 'ABSPATH' ) ) {\n\texit;\n}\n\n"
			. '$lhc_proxy_class = ' . var_export( $class, true ) . ";\n"
			. 'if ( is_readable( $lhc_proxy_class ) && in_array( ' . var_export( $plugin, true ) . ", (array) get_option( 'active_plugins', array() ), true ) ) {\n"
			. "\trequire_once \$lhc_proxy_class;\n\tLHC_Proxy::apply();\n}\nunset( \$lhc_proxy_class );\n";
		if ( ! is_file( $path ) || file_get_contents( $path ) !== $code ) {
			file_put_contents( $path, $code, LOCK_EX );
		}
	}

	/**
	 * Removes the must-use file.
	 */
	public static function remove_loader() {
		$path = self::loader_path();
		if ( is_file( $path ) ) {
			@unlink( $path );
		}
	}

	/**
	 * On activation the file comes back if there is a list.
	 */
	public static function activate() {
		if ( self::entries() ) {
			self::write_loader();
		}
	}
}
