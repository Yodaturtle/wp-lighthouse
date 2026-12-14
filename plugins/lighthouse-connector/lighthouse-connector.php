<?php
/**
 * Plugin Name:       WP Lighthouse Connector
 * Description:       Connects this site with a Lighthouse instance for central management of updates, plugins and inventory.
 * Version:           1.7.0
 * Requires at least: 6.2
 * Requires PHP:      7.3
 * Author:            Nassi
 * License:           GPL-3.0-or-later
 * License URI:       https://www.gnu.org/licenses/gpl-3.0.html
 * Text Domain:       lighthouse-connector
 * Domain Path:       /languages
 * Update URI:        false
 *
 * Copyright (C) 2026 Nassi
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

define( 'LHC_VERSION', '1.7.0' );
define( 'LHC_FILE', __FILE__ );
define( 'LHC_DIR', plugin_dir_path( __FILE__ ) );
define( 'LHC_PROTOCOL', 1 );

/**
 * Loads a class of the connector when it is first used. A request of a visitor needs only a
 * few of them; the rest stays unread until Lighthouse or the backend asks for it.
 *
 * @param string $class_name Class name.
 */
function lhc_autoload( $class_name ) {
	if ( 0 !== strpos( $class_name, 'LHC_' ) ) {
		return;
	}
	$file = LHC_DIR . 'includes/class-' . strtolower( str_replace( '_', '-', $class_name ) ) . '.php';
	if ( is_file( $file ) ) {
		require_once $file;
	}
}
spl_autoload_register( 'lhc_autoload' );

// The visitor's address behind trusted proxies comes first, before other plugins read it
// (the must-use file of the connector does this even earlier).
LHC_Proxy::apply();

/**
 * Whether the connector is switched off by the local kill switch.
 * Adding define( 'LIGHTHOUSE_CONNECTOR_DISABLED', true ); to wp-config.php stops all remote access at once.
 *
 * @return bool
 */
function lhc_is_disabled() {
	return ( defined( 'LIGHTHOUSE_CONNECTOR_DISABLED' ) && LIGHTHOUSE_CONNECTOR_DISABLED ) || is_multisite();
}

/**
 * Loads the translations that come with the connector. Commands from Lighthouse run after init,
 * so their messages follow the language of the site.
 */
function lhc_load_textdomain() {
	load_plugin_textdomain( 'lighthouse-connector', false, dirname( plugin_basename( __FILE__ ) ) . '/languages' );
}
add_action( 'init', 'lhc_load_textdomain', 0 );

LHC_Tech_User::init();
// Lighthouse reads the settings of the connector in any kind of request; its page exists in
// the backend only.
add_filter( 'lighthouse_connector_settings', array( 'LHC_Admin', 'provider' ), 10, 2 );
if ( is_admin() ) {
	LHC_Admin::init();
	LHC_Privacy::init();
	// A pairing package that came with the connector is used on the first view of the backend.
	add_action( 'admin_init', array( 'LHC_Provision', 'run' ) );
}
LHC_Heartbeat::init();
LHC_Guard::init();
if ( ! lhc_is_disabled() ) {
	LHC_Harden::init();
	LHC_Security::init();
	LHC_Features::init();
	LHC_Events::init();
	LHC_Activity::init();
	LHC_Health::init();
	LHC_Headers::init();
	LHC_Rest::init();
	LHC_Installer::init();
	LHC_Pull::init();
	LHC_Queue::init();
	LHC_Updates::init();
	LHC_Core_Settings::init();
	LHC_Embed::init();
	LHC_Menu::init();
}

register_activation_hook( __FILE__, array( 'LHC_Heartbeat', 'schedule' ) );
register_activation_hook( __FILE__, array( 'LHC_Proxy', 'activate' ) );
register_activation_hook( __FILE__, array( 'LHC_Provision', 'run' ) );
register_deactivation_hook( __FILE__, 'lhc_on_deactivate' );

/**
 * Deactivation ends the remote access immediately: the schedule stops and the
 * sessions of the technical user are destroyed. The pairing itself is kept so
 * that reactivating the plugin restores the connection.
 */
function lhc_on_deactivate() {
	LHC_Heartbeat::unschedule();
	LHC_Pull::unschedule();
	// Without the connector the proxies are no longer applied; the must-use file goes as well.
	LHC_Proxy::remove_loader();
	wp_clear_scheduled_hook( LHC_Queue::HOOK );
	wp_clear_scheduled_hook( LHC_Health::HOOK );
	foreach ( LHC_State::slots() as $slot ) {
		LHC_State::in_slot( $slot, array( 'LHC_Tech_User', 'destroy_sessions' ) );
	}
}
