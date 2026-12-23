<?php
/**
 * Removing the plugin removes the working folder of a restore with what lies in it: an uploaded
 * backup, what was unpacked from it and the state. Nothing else is kept by the plugin.
 *
 * @package LighthouseRestore
 */

defined( 'WP_UNINSTALL_PLUGIN' ) || exit;

require_once __DIR__ . '/includes/class-lhr-work.php';

LHR_Work::clear();
