<?php
/**
 * Removes everything the connector stored when the plugin is deleted.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'WP_UNINSTALL_PLUGIN' ) ) {
	exit;
}

require_once __DIR__ . '/includes/class-lhc-cleanup.php';

$lhc_global   = get_option( 'lhc_global', array() );
$lhc_reassign = is_array( $lhc_global ) && ! empty( $lhc_global['reassign_to'] ) ? (int) $lhc_global['reassign_to'] : 0;
$lhc_users    = array();
// Every connection has a technical user of its own; the first one may still name who takes over its content.
for ( $lhc_slot = 1; $lhc_slot <= LHC_Cleanup::MAX_SLOTS; $lhc_slot++ ) {
	$lhc_state = get_option( LHC_Cleanup::option( 'lhc_state', $lhc_slot ), array() );
	$lhc_user  = is_array( $lhc_state ) && ! empty( $lhc_state['tech_user_id'] ) ? (int) $lhc_state['tech_user_id'] : 0;
	if ( $lhc_user && get_user_meta( $lhc_user, 'lhc_tech_user', true ) ) {
		$lhc_users[] = $lhc_user;
	}
	if ( 1 === $lhc_slot && ! $lhc_reassign && is_array( $lhc_state ) && ! empty( $lhc_state['reassign_to'] ) ) {
		$lhc_reassign = (int) $lhc_state['reassign_to'];
	}
}
if ( $lhc_users ) {
	require_once ABSPATH . 'wp-admin/includes/user.php';
	if ( ! $lhc_reassign || ! get_userdata( $lhc_reassign ) || in_array( $lhc_reassign, $lhc_users, true ) ) {
		$lhc_admins   = get_users(
			array(
				'role'    => 'administrator',
				'exclude' => $lhc_users,
				'number'  => 1,
				'fields'  => 'ID',
				'orderby' => 'ID',
			)
		);
		$lhc_reassign = $lhc_admins ? (int) $lhc_admins[0] : null;
	}
	foreach ( $lhc_users as $lhc_user ) {
		wp_delete_user( $lhc_user, $lhc_reassign );
	}
}

LHC_Cleanup::run();
