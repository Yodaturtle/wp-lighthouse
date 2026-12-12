<?php
/**
 * Security notes shared between the Lighthouse instances of one site.
 *
 * Every connection stores what its instance decided about the findings of this site, its
 * exceptions and its way of checking from outside. Each connection writes only its own entry;
 * the report of every connection carries the entries of the others. The instances never talk to
 * each other; the site is where they meet.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Shared notes of the instances and the identity of the site.
 */
class LHC_Shared {

	const OPTION     = 'lhc_shared_security';
	const OPTION_UID = 'lhc_site_uid';

	const DECISIONS   = array( 'accepted', 'irrelevant', 'intended', 'confirmed' );
	const PROBE_MODES = array( '', 'off', 'gentle', 'standard', 'full' );
	const MAX_ITEMS   = 500;

	/**
	 * Identity of this site that stays the same for every connection; it lets an instance
	 * recognise a site it reaches on two ways.
	 *
	 * @return string
	 */
	public static function site_uid() {
		$uid = (string) get_option( self::OPTION_UID, '' );
		if ( ! preg_match( '/^[a-f0-9-]{36}$/', $uid ) ) {
			$uid = wp_generate_uuid4();
			update_option( self::OPTION_UID, $uid, true );
		}
		return $uid;
	}

	/**
	 * Replaces the entry of the connection in use.
	 *
	 * @param array $args decisions, exceptions, probe.
	 * @return array|WP_Error
	 */
	public static function save( array $args ) {
		$entry = self::clean( $args );
		if ( is_wp_error( $entry ) ) {
			return $entry;
		}
		$all                               = self::all();
		$all[ (string) LHC_State::slot() ] = $entry;
		update_option( self::OPTION, $all, false );
		return array(
			'message'    => __( 'Saved.', 'lighthouse-connector' ),
			'decisions'  => count( $entry['decisions'] ),
			'exceptions' => count( $entry['exceptions'] ),
		);
	}

	/**
	 * Entries of the other connections, with the name of their instance.
	 *
	 * @return array[]
	 */
	public static function others() {
		$own = LHC_State::slot();
		$out = array();
		foreach ( self::all() as $slot => $entry ) {
			$slot = (int) $slot;
			if ( $slot === $own || ! in_array( $slot, LHC_State::paired_slots( true ), true ) ) {
				continue;
			}
			// An instance that noted nothing stays unnamed.
			if ( ! $entry['decisions'] && ! $entry['exceptions'] && '' === $entry['probe'] ) {
				continue;
			}
			$name  = (string) LHC_State::state_of( $slot, 'instance_name' );
			$out[] = array(
				'instance'   => '' !== $name ? $name : 'Lighthouse',
				'decisions'  => $entry['decisions'],
				'exceptions' => $entry['exceptions'],
				'probe'      => $entry['probe'],
				'at'         => (int) $entry['at'],
			);
		}
		return $out;
	}

	/**
	 * Removes the entry of a connection that is gone.
	 *
	 * @param int $slot Slot.
	 */
	public static function forget( $slot ) {
		$all = self::all();
		if ( isset( $all[ (string) (int) $slot ] ) ) {
			unset( $all[ (string) (int) $slot ] );
			update_option( self::OPTION, $all, false );
		}
	}

	/**
	 * All entries by slot.
	 *
	 * @return array
	 */
	private static function all() {
		$all = get_option( self::OPTION, array() );
		return is_array( $all ) ? $all : array();
	}

	/**
	 * Checks an entry sent by Lighthouse.
	 *
	 * @param array $args decisions, exceptions, probe.
	 * @return array|WP_Error
	 */
	private static function clean( array $args ) {
		$decisions = isset( $args['decisions'] ) && is_array( $args['decisions'] ) ? $args['decisions'] : array();
		$excepts   = isset( $args['exceptions'] ) && is_array( $args['exceptions'] ) ? $args['exceptions'] : array();
		if ( count( $decisions ) > self::MAX_ITEMS || count( $excepts ) > self::MAX_ITEMS ) {
			return new WP_Error( 'lhc_invalid', __( 'Too many entries.', 'lighthouse-connector' ) );
		}
		$probe = isset( $args['probe'] ) ? (string) $args['probe'] : '';
		if ( ! in_array( $probe, self::PROBE_MODES, true ) ) {
			return new WP_Error( 'lhc_invalid', __( 'Unknown kind of outside check.', 'lighthouse-connector' ) );
		}
		$out = array(
			'decisions'  => array(),
			'exceptions' => array(),
			'probe'      => $probe,
			'at'         => time(),
		);
		foreach ( $decisions as $item ) {
			if ( ! is_array( $item ) ) {
				return new WP_Error( 'lhc_invalid', __( 'Invalid decision.', 'lighthouse-connector' ) );
			}
			$key      = isset( $item['key'] ) ? (string) $item['key'] : '';
			$decision = isset( $item['decision'] ) ? (string) $item['decision'] : '';
			if ( ! preg_match( '/^[A-Za-z0-9_:.\-]{1,160}$/', $key ) || ! in_array( $decision, self::DECISIONS, true ) ) {
				return new WP_Error( 'lhc_invalid', __( 'Invalid decision.', 'lighthouse-connector' ) );
			}
			$out['decisions'][] = array(
				'key'      => $key,
				'decision' => $decision,
				'note'     => self::text( $item, 'note', 300 ),
				'by'       => self::text( $item, 'by', 120 ),
				'at'       => isset( $item['at'] ) ? max( 0, (int) $item['at'] ) : 0,
				'basis'    => self::text( $item, 'basis', 80 ),
			);
		}
		foreach ( $excepts as $item ) {
			if ( ! is_array( $item ) ) {
				return new WP_Error( 'lhc_invalid', __( 'Invalid exception.', 'lighthouse-connector' ) );
			}
			$key  = isset( $item['key'] ) ? (string) $item['key'] : '';
			$path = isset( $item['path'] ) ? (string) $item['path'] : '';
			if ( ! preg_match( '/^[A-Za-z0-9_:.\-]{1,160}$/', $key ) || '' === $path || strlen( $path ) > 300 || false !== strpos( $path, "\0" ) ) {
				return new WP_Error( 'lhc_invalid', __( 'Invalid exception.', 'lighthouse-connector' ) );
			}
			$out['exceptions'][] = array(
				'key'  => $key,
				'path' => $path,
				'note' => self::text( $item, 'note', 300 ),
				'by'   => self::text( $item, 'by', 120 ),
				'at'   => isset( $item['at'] ) ? max( 0, (int) $item['at'] ) : 0,
			);
		}
		return $out;
	}

	/**
	 * A text field of an entry, without markup and cut to its length.
	 *
	 * @param array  $item Entry.
	 * @param string $key  Field.
	 * @param int    $max  Length in characters.
	 * @return string
	 */
	private static function text( array $item, $key, $max ) {
		$value = isset( $item[ $key ] ) ? sanitize_text_field( (string) $item[ $key ] ) : '';
		return function_exists( 'mb_substr' ) ? mb_substr( $value, 0, $max ) : substr( $value, 0, $max );
	}
}
