<?php
/**
 * Works on the restore in progress and reports where it stands. Called by the backend page with
 * the token of the restore; loads only the base of WordPress, because the dump replaces plugins,
 * options and users while it runs.
 *
 * @package LighthouseRestore
 */

// phpcs:disable WordPress.Security.NonceVerification -- the token of the restore takes the place of the nonce.
if ( 'POST' !== ( $_SERVER['REQUEST_METHOD'] ?? '' ) ) {
	http_response_code( 405 );
	exit;
}

define( 'SHORTINIT', true );

$lhr_load = '';
$lhr_dir  = __DIR__;
for ( $lhr_i = 0; $lhr_i < 8 && '' === $lhr_load; $lhr_i++ ) {
	$lhr_dir = dirname( $lhr_dir );
	foreach ( array( $lhr_dir . '/wp-load.php', $lhr_dir . '/wp/wp-load.php' ) as $lhr_try ) {
		if ( is_file( $lhr_try ) ) {
			$lhr_load = $lhr_try;
			break;
		}
	}
}
if ( '' === $lhr_load ) {
	http_response_code( 500 );
	exit;
}

header( 'Content-Type: application/json; charset=utf-8' );
header( 'Cache-Control: no-store' );
header( 'X-Content-Type-Options: nosniff' );

require $lhr_load;
require __DIR__ . '/includes/class-lhr-work.php';
require __DIR__ . '/includes/class-lhr-engine.php';

$lhr_token = isset( $_POST['token'] ) ? (string) $_POST['token'] : '';
$lhr_state = LHR_Work::state();
if ( ! $lhr_state || empty( $lhr_state['token'] ) || '' === $lhr_token || ! hash_equals( (string) $lhr_state['token'], hash( 'sha256', $lhr_token ) ) ) {
	http_response_code( 404 );
	echo '{}';
	exit;
}
echo wp_json_encode( LHR_Engine::step( $lhr_state ) );
