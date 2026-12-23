<?php
/**
 * Plugin Name:       WP Lighthouse Restore
 * Description:       Restores a backup made by Lighthouse onto this site, without a connection to Lighthouse.
 * Version:           1.0.1
 * Requires at least: 6.2
 * Requires PHP:      8.0
 * Author:            Nassi
 * License:           GPL-3.0-or-later
 * License URI:       https://www.gnu.org/licenses/gpl-3.0.html
 * Text Domain:       lighthouse-restore
 * Domain Path:       /languages
 * Update URI:        false
 *
 * Copyright (C) 2026 Nassi
 * SPDX-License-Identifier: GPL-3.0-or-later
 *
 * @package LighthouseRestore
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

define( 'LHR_VERSION', '1.0.1' );
define( 'LHR_FILE', __FILE__ );
define( 'LHR_DIR', plugin_dir_path( __FILE__ ) );

require_once LHR_DIR . 'includes/class-lhr-work.php';
require_once LHR_DIR . 'includes/class-lhr-source.php';
require_once LHR_DIR . 'includes/class-lhr-admin.php';

add_action(
	'init',
	function () {
		load_plugin_textdomain( 'lighthouse-restore', false, dirname( plugin_basename( __FILE__ ) ) . '/languages' );
	}
);

LHR_Admin::boot();
