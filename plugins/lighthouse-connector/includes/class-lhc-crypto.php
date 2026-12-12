<?php
/**
 * Signature helpers.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Ed25519 signatures through the Sodium extension that ships with PHP and WordPress.
 */
class LHC_Crypto {

	/**
	 * Creates a new key pair for this site.
	 *
	 * @return array{secret:string,public:string} Base64 encoded keys.
	 */
	public static function new_keypair() {
		$pair = sodium_crypto_sign_keypair();
		return array(
			// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode -- key transport encoding.
			'secret' => base64_encode( sodium_crypto_sign_secretkey( $pair ) ),
			// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode
			'public' => base64_encode( sodium_crypto_sign_publickey( $pair ) ),
		);
	}

	/**
	 * Verifies a detached signature.
	 *
	 * @param string $message    Signed bytes.
	 * @param string $signature  Base64 signature.
	 * @param string $public_key Base64 public key.
	 * @return bool
	 */
	public static function verify( $message, $signature, $public_key ) {
		// phpcs:disable WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode
		$sig = base64_decode( (string) $signature, true );
		$key = base64_decode( (string) $public_key, true );
		// phpcs:enable
		if ( false === $sig || false === $key || SODIUM_CRYPTO_SIGN_BYTES !== strlen( $sig ) || SODIUM_CRYPTO_SIGN_PUBLICKEYBYTES !== strlen( $key ) ) {
			return false;
		}
		try {
			return sodium_crypto_sign_verify_detached( $sig, (string) $message, $key );
		} catch ( Exception $e ) {
			return false;
		}
	}

	/**
	 * Signs a message with the secret key of this site.
	 *
	 * @param string $message Bytes to sign.
	 * @return string Base64 signature, empty when the site has no key.
	 */
	public static function sign( $message ) {
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode
		$secret = base64_decode( (string) LHC_State::value( 'site_secret' ), true );
		if ( false === $secret || SODIUM_CRYPTO_SIGN_SECRETKEYBYTES !== strlen( $secret ) ) {
			return '';
		}
		// phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode
		return base64_encode( sodium_crypto_sign_detached( (string) $message, $secret ) );
	}

	/**
	 * Fingerprint both sides display so the administrator can compare them.
	 *
	 * @param string $instance_key Base64 public key of the Lighthouse instance.
	 * @param string $site_key     Base64 public key of this site.
	 * @return string
	 */
	public static function fingerprint( $instance_key, $site_key ) {
		$hex = strtoupper( substr( hash( 'sha256', $instance_key . "\0" . $site_key . "\0" ), 0, 16 ) );
		return implode( '-', str_split( $hex, 4 ) );
	}

	/**
	 * Canonical bytes that Lighthouse signs for every repository package.
	 *
	 * @param string $slug    Plugin slug.
	 * @param string $version Version.
	 * @param string $sha256  Hex digest of the package.
	 * @param int    $size    Size in bytes.
	 * @return string
	 */
	public static function package_manifest( $slug, $version, $sha256, $size ) {
		return "lighthouse-package-v1\n" . $slug . "\n" . $version . "\n" . $sha256 . "\n" . (int) $size;
	}

	/**
	 * Text a theme package signature covers. It differs from the one of a plugin, so a plugin
	 * package is never accepted as a theme, nor the reverse.
	 *
	 * @param string $slug    Theme folder.
	 * @param string $version Version.
	 * @param string $sha256  Hash of the package.
	 * @param int    $size    Size in bytes.
	 * @return string
	 */
	public static function theme_manifest( $slug, $version, $sha256, $size ) {
		return "lighthouse-theme-v1\n" . $slug . "\n" . $version . "\n" . $sha256 . "\n" . (int) $size;
	}

	/**
	 * Random token as hex string.
	 *
	 * @param int $bytes Number of random bytes.
	 * @return string
	 */
	public static function token( $bytes = 32 ) {
		return bin2hex( random_bytes( $bytes ) );
	}
}
