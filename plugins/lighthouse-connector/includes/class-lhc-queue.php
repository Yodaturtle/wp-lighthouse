<?php
/**
 * Queue of commands on the site.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Changing commands pushed by Lighthouse are stored here after their check and answered at
 * once; the site then works through them on its own and reports every result separately
 * (POST /connector/v1/result). A command therefore finishes even when the connection to
 * Lighthouse breaks in between, and results that cannot be delivered wait in the outbox.
 * The queue lives in the database, so an update of the connector itself does not lose it.
 */
class LHC_Queue {

	const OPTION = 'lhc_queue';
	const HOOK   = 'lhc_queue_run';
	const LOCK   = 'lhc_poll_lock';

	/**
	 * Whether this request holds the lock.
	 *
	 * @var bool
	 */
	private static $locked = false;

	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_action( self::HOOK, array( __CLASS__, 'run' ) );
	}

	/**
	 * Commands that go through the queue.
	 *
	 * @param string $name Command name.
	 * @return bool
	 */
	public static function queueable( $name ) {
		return in_array( $name, array( 'plugin.install', 'plugin.update', 'plugin.activate', 'plugin.deactivate', 'plugin.delete', 'theme.install', 'theme.activate', 'theme.delete', 'theme.update', 'translations.update', 'core.update' ), true );
	}

	/**
	 * Commands waiting in the queue.
	 *
	 * @return array[]
	 */
	public static function entries() {
		$queue = get_option( self::OPTION, array() );
		return is_array( $queue ) ? array_values( $queue ) : array();
	}

	/**
	 * Stores the queue.
	 *
	 * @param array $queue Entries.
	 */
	private static function save( array $queue ) {
		if ( false === get_option( self::OPTION, false ) ) {
			add_option( self::OPTION, array_values( $queue ), '', false );
		} else {
			update_option( self::OPTION, array_values( $queue ), false );
		}
	}

	/**
	 * Adds a verified command. WP-Cron picks the queue up should this request not get to it.
	 *
	 * @param array $command Verified envelope.
	 */
	public static function add( array $command ) {
		$queue   = self::entries();
		$queue[] = array(
			'command'  => $command,
			'received' => time(),
			'slot'     => LHC_State::slot(),
		);
		self::save( $queue );
		if ( ! wp_next_scheduled( self::HOOK ) ) {
			wp_schedule_single_event( time() + MINUTE_IN_SECONDS, self::HOOK );
		}
	}

	/**
	 * Takes the waiting commands of one connection out of the queue.
	 *
	 * @param int $slot Slot.
	 */
	public static function drop_slot( $slot ) {
		$queue = self::entries();
		$kept  = array();
		foreach ( $queue as $entry ) {
			if ( (int) ( isset( $entry['slot'] ) ? $entry['slot'] : 1 ) !== (int) $slot ) {
				$kept[] = $entry;
			}
		}
		if ( count( $kept ) !== count( $queue ) ) {
			self::save( $kept );
		}
	}

	/**
	 * Takes the oldest command off the queue.
	 *
	 * @return array|null
	 */
	private static function shift() {
		$queue = self::entries();
		if ( ! $queue ) {
			return null;
		}
		$entry = array_shift( $queue );
		self::save( $queue );
		return $entry;
	}

	/**
	 * Takes the lock shared by the queue and pull mode. A run that died leaves a lock that
	 * expires after a while.
	 *
	 * @return bool
	 */
	public static function lock() {
		$taken = add_option( self::LOCK, time(), '', false );
		if ( ! $taken && (int) get_option( self::LOCK, 0 ) < time() - 15 * MINUTE_IN_SECONDS ) {
			update_option( self::LOCK, time(), false );
			$taken = true;
		}
		if ( $taken && ! self::$locked ) {
			self::$locked = true;
			// Also released when a command ends the request early.
			register_shutdown_function( array( __CLASS__, 'release' ) );
		}
		return $taken;
	}

	/**
	 * Releases the lock of this request.
	 */
	public static function release() {
		if ( self::$locked ) {
			self::$locked = false;
			delete_option( self::LOCK );
		}
	}

	/**
	 * Sends the confirmation to Lighthouse, ends the response and works through the queue
	 * in the same PHP process. The work goes on when the connection is gone.
	 *
	 * @param string $body      Signed confirmation.
	 * @param string $signature Its signature.
	 */
	public static function respond_and_run( $body, $signature ) {
		ignore_user_abort( true );
		if ( function_exists( 'set_time_limit' ) ) {
			@set_time_limit( 900 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- not allowed on every host.
		}
		@ini_set( 'zlib.output_compression', '0' ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged,WordPress.PHP.IniSet.Risky -- the length must stay exact.
		while ( ob_get_level() > 0 ) {
			ob_end_clean();
		}
		if ( ! headers_sent() ) {
			status_header( 200 );
			header( 'Content-Type: application/json; charset=utf-8' );
			header( LHC_Rest::SIGNATURE . ': ' . $signature );
			header( 'Cache-Control: no-store' );
			header( 'Content-Length: ' . strlen( $body ) );
			header( 'Connection: close' );
		}
		echo $body; // phpcs:ignore WordPress.Security.EscapeOutput.OutputNotEscaped -- signed JSON.
		if ( function_exists( 'fastcgi_finish_request' ) ) {
			fastcgi_finish_request();
		} else {
			flush();
		}
		self::run();
		exit;
	}

	/**
	 * Whether a command changed the connector plugin itself.
	 *
	 * @param array $command Command.
	 * @return bool
	 */
	private static function touches_self( array $command ) {
		return LHC_Commands::touches_self( isset( $command['args'] ) && is_array( $command['args'] ) ? $command['args'] : array() );
	}

	/**
	 * Delivers waiting results and executes the queued commands one after the other.
	 *
	 * @return int Number of executed commands.
	 */
	public static function run() {
		if ( ! LHC_State::any_paired() || lhc_is_disabled() || ! self::lock() ) {
			return 0;
		}
		$count    = 0;
		$continue = false;
		$before   = LHC_State::use_slot( null );
		try {
			LHC_Pull::flush_all();
			// One queue for the whole site: commands of all connections run one after the other,
			// each in the context of the connection it came from.
			$entry = self::shift();
			while ( null !== $entry ) {
				LHC_State::use_slot( isset( $entry['slot'] ) ? (int) $entry['slot'] : 1 );
				if ( LHC_State::is_paired() ) {
					$signed = LHC_Rest::execute( $entry['command'], true );
					LHC_Pull::keep( $signed[0], $signed[1] );
					LHC_Pull::deliver( $signed[0], $signed[1] );
					++$count;
					if ( self::touches_self( $entry['command'] ) || LHC_Installer::stale() ) {
						// The connector was replaced on disk, or a plugin was switched on or off;
						// the rest runs in a fresh request with the code that is active by then.
						$continue = true;
						break;
					}
				}
				$entry = LHC_State::any_paired() ? self::shift() : null;
			}
		} finally {
			LHC_State::use_slot( $before );
			self::release();
		}
		if ( $continue && self::entries() ) {
			wp_clear_scheduled_hook( self::HOOK );
			wp_schedule_single_event( time(), self::HOOK );
			if ( function_exists( 'spawn_cron' ) ) {
				spawn_cron();
			}
			return $count;
		}
		// Results Lighthouse did not take are offered again shortly.
		if ( ( LHC_Pull::pending() || self::entries() ) && ! wp_next_scheduled( self::HOOK ) ) {
			wp_schedule_single_event( time() + 2 * MINUTE_IN_SECONDS, self::HOOK );
		}
		return $count;
	}
}
