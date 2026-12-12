<?php
/**
 * Pull mode.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * For sites that Lighthouse cannot reach: the site asks for work once a minute through
 * WP-Cron. Lighthouse hands out one signed command at a time; it is checked exactly like
 * a pushed one (LHC_Rest::process) and the signed answer is sent back, which returns the
 * next command. Answers that could not be delivered wait in an outbox for the next run.
 * While somebody works on the site in Lighthouse, a run keeps asking with polls that wait
 * there for work (session poll), so commands run at once instead of with the next minute.
 */
class LHC_Pull {

	const HOOK     = 'lhc_poll';
	const HOOK_NOW = 'lhc_poll_now';
	const SCHEDULE = 'lhc_minute';
	const OUTBOX   = 'lhc_outbox';
	const MAX_RUN  = 240;
	const MAX_CMDS = 20;

	/**
	 * Seconds one poll may wait for work while somebody works on the site in Lighthouse.
	 */
	const SESSION_WAIT = 20;

	/**
	 * Transient naming the run that keeps a session poll going; one per site at a time.
	 */
	const SESSION_RUN = 'lhc_pull_session';

	/**
	 * Seconds Lighthouse said the session still lasts, from its last signed answer.
	 *
	 * @var int
	 */
	private static $session = 0;


	/**
	 * Registers the hooks.
	 */
	public static function init() {
		add_filter( 'cron_schedules', array( __CLASS__, 'schedules' ) ); // phpcs:ignore WordPress.WP.CronInterval.CronSchedulesInterval -- pull mode needs one minute.
		add_action( self::HOOK, array( __CLASS__, 'run_all' ) );
		add_action( self::HOOK_NOW, array( __CLASS__, 'run_all' ) );
		add_action( 'init', array( __CLASS__, 'sync_schedule' ) );
		// WordPress runs its cron only while PHP runs; behind a page cache visitors do not start
		// it. A visit to the backend asks as well, at most once a minute.
		add_action( 'admin_init', array( __CLASS__, 'kick' ) );
		// A visit to the backend also sets the start record right, should it ever be off.
		add_action( 'admin_init', array( 'LHC_Boot', 'sync' ) );
	}

	/**
	 * Transient that keeps backend visits from asking more than once a minute.
	 */
	const KICKED = 'lhc_pull_kicked';

	/**
	 * Asks for work after the backend page went out, when the last poll is a minute old.
	 */
	public static function kick() {
		if ( wp_doing_ajax() || wp_doing_cron() || get_transient( self::KICKED ) || ! self::any_active() ) {
			return;
		}
		set_transient( self::KICKED, 1, MINUTE_IN_SECONDS );
		add_action(
			'shutdown',
			function () {
				if ( function_exists( 'fastcgi_finish_request' ) ) {
					// The page is complete for the browser; the poll runs after it.
					fastcgi_finish_request();
					// Commands run as they do in the cron, not as the person who opened the backend.
					wp_set_current_user( 0 );
					self::run_all();
				} else {
					self::run_soon();
				}
			},
			PHP_INT_MAX
		);
	}

	/**
	 * Address a cron job of the hosting provider calls every minute, so that polling does not
	 * depend on visitors.
	 *
	 * @return string
	 */
	public static function cron_url() {
		return site_url( 'wp-cron.php?doing_wp_cron' );
	}

	/**
	 * Adds the one-minute interval.
	 *
	 * @param array $schedules Schedules.
	 * @return array
	 */
	public static function schedules( $schedules ) {
		$schedules[ self::SCHEDULE ] = array(
			'interval' => MINUTE_IN_SECONDS,
			'display'  => __( 'Every minute (Lighthouse)', 'lighthouse-connector' ),
		);
		return $schedules;
	}

	/**
	 * Current mode: "push" (Lighthouse calls the site) or "pull" (the site asks for work).
	 *
	 * @return string
	 */
	public static function mode() {
		return 'pull' === LHC_State::value( 'mode', 'push' ) ? 'pull' : 'push';
	}

	/**
	 * Whether this site asks Lighthouse for work.
	 *
	 * @return bool
	 */
	public static function active() {
		return LHC_State::is_paired() && 'pull' === self::mode() && ! lhc_is_disabled();
	}

	/**
	 * Switches the mode. Only Lighthouse decides it: through the pairing package, a signed
	 * command or a signed answer.
	 *
	 * @param string $mode New mode.
	 * @return bool Whether the mode changed.
	 */
	public static function set_mode( $mode ) {
		$mode = 'pull' === $mode ? 'pull' : 'push';
		if ( self::mode() === $mode ) {
			self::sync_schedule();
			return false;
		}
		LHC_State::update( array( 'mode' => $mode ) );
		LHC_State::log( 'mode', '', true, 'pull' === $mode ? __( 'Polling mode switched on', 'lighthouse-connector' ) : __( 'Polling mode switched off', 'lighthouse-connector' ) );
		self::sync_schedule();
		return true;
	}

	/**
	 * Whether any connection fetches its commands itself.
	 *
	 * @return bool
	 */
	public static function any_active() {
		foreach ( LHC_State::paired_slots() as $slot ) {
			if ( LHC_State::in_slot( $slot, array( __CLASS__, 'active' ) ) ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Keeps the schedule in line with the mode.
	 */
	public static function sync_schedule() {
		$next = wp_next_scheduled( self::HOOK );
		if ( LHC_Boot::pull() ) {
			if ( ! $next ) {
				wp_schedule_event( time() + 5, self::SCHEDULE, self::HOOK );
			}
		} elseif ( $next ) {
			wp_clear_scheduled_hook( self::HOOK );
		}
	}

	/**
	 * Removes the schedule.
	 */
	public static function unschedule() {
		wp_clear_scheduled_hook( self::HOOK );
		wp_clear_scheduled_hook( self::HOOK_NOW );
	}

	/**
	 * Asks for a run in a fresh request as soon as possible, besides the regular schedule.
	 */
	public static function run_soon() {
		if ( ! wp_next_scheduled( self::HOOK_NOW ) ) {
			wp_schedule_single_event( time(), self::HOOK_NOW );
		}
		if ( function_exists( 'spawn_cron' ) ) {
			spawn_cron();
		}
	}

	/**
	 * Keeps an answer for the next run.
	 *
	 * @param string $body      Signed answer.
	 * @param string $signature Its signature.
	 */
	public static function keep( $body, $signature ) {
		$name        = LHC_State::name( self::OUTBOX );
		$box         = get_option( $name, array() );
		$box         = is_array( $box ) ? $box : array();
		$key         = md5( $body );
		$box[ $key ] = array( $body, $signature );
		// A broken connection must not let the outbox grow without limit.
		$box = array_slice( $box, -20, null, true );
		if ( false === get_option( $name, false ) ) {
			add_option( $name, $box, '', false );
		} else {
			update_option( $name, $box, false );
		}
	}

	/**
	 * Drops a delivered answer from the outbox.
	 *
	 * @param string $body Signed answer.
	 */
	private static function forget( $body ) {
		$name = LHC_State::name( self::OUTBOX );
		$box  = get_option( $name, array() );
		if ( is_array( $box ) && isset( $box[ md5( $body ) ] ) ) {
			unset( $box[ md5( $body ) ] );
			update_option( $name, $box, false );
		}
	}

	/**
	 * Sends the kept answers of every connection.
	 */
	public static function flush_all() {
		foreach ( LHC_State::paired_slots() as $slot ) {
			LHC_State::in_slot( $slot, array( __CLASS__, 'flush_outbox' ) );
		}
	}

	/**
	 * Whether any connection still holds answers Lighthouse has not taken.
	 *
	 * @return bool
	 */
	public static function pending() {
		foreach ( LHC_State::paired_slots() as $slot ) {
			if ( get_option( LHC_State::name( self::OUTBOX, $slot ), array() ) ) {
				return true;
			}
		}
		return false;
	}

	/**
	 * Sends the answers that wait in the outbox. Stops at the first failure.
	 *
	 * @return true|WP_Error
	 */
	public static function flush_outbox() {
		$box = get_option( LHC_State::name( self::OUTBOX ), array() );
		foreach ( is_array( $box ) ? $box : array() as $item ) {
			$answer = self::deliver( $item[0], $item[1] );
			if ( is_wp_error( $answer ) ) {
				return $answer;
			}
		}
		return true;
	}

	/**
	 * Delivers one signed answer, whatever the mode, and drops it from the outbox.
	 *
	 * @param string $body      Signed answer.
	 * @param string $signature Its signature.
	 * @return array|WP_Error Reply of Lighthouse.
	 */
	public static function deliver( $body, $signature ) {
		return self::send_result( $body, $signature, true );
	}

	/**
	 * Scheduled run: every connection in pull mode asks its instance for work. A scheduled
	 * run stays while somebody works on the site in Lighthouse (session poll).
	 *
	 * @param bool $quick Ask once and return, without the session poll.
	 */
	public static function run_all( $quick = false ) {
		$session = ! $quick;
		foreach ( LHC_State::paired_slots( true ) as $slot ) {
			if ( LHC_State::in_slot( $slot, array( __CLASS__, 'active' ) ) ) {
				LHC_State::in_slot(
					$slot,
					function () use ( $session ) {
						return self::run( $session );
					}
				);
			}
		}
	}

	/**
	 * Asks Lighthouse for work and executes it.
	 *
	 * @param bool $session Keep asking while somebody works on the site in Lighthouse.
	 * @return array{ok:bool,commands:int,message:string}
	 */
	public static function run( $session = false ) {
		$again  = false;
		$result = self::work( $again, (bool) $session );
		if ( $again ) {
			self::run_soon();
		}
		return $result;
	}

	/**
	 * One run under the lock.
	 *
	 * @param bool $again   Set when the rest has to wait for a fresh request.
	 * @param bool $session Keep asking while somebody works on the site in Lighthouse.
	 * @return array{ok:bool,commands:int,message:string}
	 */
	private static function work( &$again, $session ) {
		if ( ! self::active() ) {
			return array(
				'ok'       => false,
				'commands' => 0,
				'message'  => __( 'Polling mode is not switched on.', 'lighthouse-connector' ),
			);
		}
		if ( ! LHC_Queue::lock() ) {
			return array(
				'ok'       => true,
				'commands' => 0,
				'message'  => __( 'A poll is already running.', 'lighthouse-connector' ),
			);
		}
		$count  = 0;
		$answer = null;
		$token  = '';
		try {
			$start = time();
			// Answers from an earlier run go out first.
			$box = get_option( LHC_State::name( self::OUTBOX ), array() );
			foreach ( is_array( $box ) ? $box : array() as $item ) {
				$answer = self::send_result( $item[0], $item[1] );
				if ( is_wp_error( $answer ) ) {
					return self::finish( false, $count, $answer->get_error_message() );
				}
			}
			if ( null === $answer ) {
				$answer = self::poll( 0 );
			}
			// While somebody works on the site in Lighthouse, the run keeps asking: each poll
			// waits there until work comes in, so it is taken at once. The run ends before its
			// time is up and asks for the next one right away. While it waits it leaves the lock
			// to the queue and to other connections; only one run per site waits at a time.
			$batch    = 0;
			$deadline = $start + self::MAX_RUN - 15;
			while ( ! is_wp_error( $answer ) ) {
				if ( empty( $answer['command'] ) || $batch >= self::MAX_CMDS ) {
					if ( ! $session || self::$session <= 0 || $count >= 5 * self::MAX_CMDS ) {
						if ( $batch >= self::MAX_CMDS ) {
							$again = true;
						}
						break;
					}
					$left = $deadline - time();
					if ( $left < 5 ) {
						$again = true;
						break;
					}
					if ( '' === $token ) {
						$token = LHC_Crypto::token( 8 );
						if ( get_transient( self::SESSION_RUN ) ) {
							break;
						}
						set_transient( self::SESSION_RUN, $token, self::MAX_RUN + 30 );
					} elseif ( get_transient( self::SESSION_RUN ) !== $token ) {
						break;
					}
					$batch = 0;
					LHC_Queue::release();
					$answer = self::poll( min( self::SESSION_WAIT, $left - 3 ) );
					if ( ! self::relock() ) {
						$answer = new WP_Error( 'lhc_busy', __( 'The site was busy with other work for too long.', 'lighthouse-connector' ) );
					}
					continue;
				}
				if ( time() >= $deadline ) {
					$again = true;
					break;
				}
				$command = $answer['command'];
				// Only a command of the instance that was asked is accepted here.
				$signed = LHC_Rest::process( isset( $command['body'] ) ? (string) $command['body'] : '', isset( $command['signature'] ) ? (string) $command['signature'] : '', true, LHC_State::slot() );
				if ( null === $signed ) {
					LHC_State::log( 'poll', '', false, __( 'Polled command is not validly signed', 'lighthouse-connector' ) );
					break;
				}
				++$count;
				++$batch;
				self::keep( $signed[0], $signed[1] );
				if ( ! self::active() || LHC_Guard::removing() ) {
					// The command ended pull mode (unpair, switch to push); the answer still goes out.
					$answer = self::send_result( $signed[0], $signed[1], true );
					break;
				}
				if ( LHC_Installer::stale() ) {
					// A plugin was switched on or off. The answer goes out with a fresh request,
					// which also takes what Lighthouse hands over next.
					$again  = true;
					$answer = array();
					break;
				}
				$answer = self::send_result( $signed[0], $signed[1] );
			}
			if ( is_wp_error( $answer ) ) {
				return self::finish( false, $count, $answer->get_error_message() );
			}
			return self::finish( true, $count, '' );
		} finally {
			if ( '' !== $token && get_transient( self::SESSION_RUN ) === $token ) {
				delete_transient( self::SESSION_RUN );
			}
			LHC_Queue::release();
		}
	}

	/**
	 * Takes the lock again after waiting for Lighthouse; the queue may hold it for a while.
	 *
	 * @return bool Whether the lock is held again.
	 */
	private static function relock() {
		$until = time() + 90;
		do {
			if ( LHC_Queue::lock() ) {
				return true;
			}
			usleep( 500000 );
		} while ( time() < $until );
		return false;
	}

	/**
	 * Records the outcome of a run.
	 *
	 * @param bool   $ok      Whether Lighthouse was reached.
	 * @param int    $count   Executed commands.
	 * @param string $message Error text.
	 * @return array{ok:bool,commands:int,message:string}
	 */
	private static function finish( $ok, $count, $message ) {
		$values = array( 'last_poll_error' => $ok ? '' : $message );
		if ( $ok ) {
			$values['last_poll'] = time();
		}
		LHC_State::update( $values );
		return array(
			'ok'       => $ok,
			'commands' => $count,
			'message'  => $message,
		);
	}

	/**
	 * Sends the poll message.
	 *
	 * @return array|WP_Error Answer of Lighthouse.
	 */
	private static function poll( $wait = self::SESSION_WAIT ) {
		$wait  = max( 0, (int) $wait );
		$limit = (int) ini_get( 'max_execution_time' );
		if ( $wait > 0 && $limit > 0 && $limit < self::MAX_RUN + 30 && function_exists( 'set_time_limit' ) ) {
			// Waiting for Lighthouse takes no processing time, but some hosts count it.
			@set_time_limit( self::MAX_RUN + 30 ); // phpcs:ignore WordPress.PHP.NoSilencedErrors.Discouraged -- may be disabled on the host.
		}
		$body = wp_json_encode(
			array(
				'v'     => LHC_PROTOCOL,
				'site'  => (string) LHC_State::value( 'site_id' ),
				'type'  => 'poll',
				'iat'   => time(),
				'nonce' => LHC_Crypto::token( 16 ),
				'data'  => array(
					'mode' => self::mode(),
					'wait' => $wait,
				),
			)
		);
		return self::request( 'poll', $body, LHC_Crypto::sign( $body ), false, $wait );
	}

	/**
	 * Delivers a signed answer and returns the reply of Lighthouse.
	 *
	 * @param string $body      Signed answer.
	 * @param string $signature Its signature.
	 * @param bool   $force     Send even though the site left pull mode.
	 * @return array|WP_Error
	 */
	private static function send_result( $body, $signature, $force = false ) {
		$answer = self::request( 'result', $body, $signature, $force );
		if ( ! is_wp_error( $answer ) ) {
			self::forget( $body );
		}
		return $answer;
	}

	/**
	 * Performs a request against Lighthouse. The reply is signed; a valid signature lets
	 * Lighthouse switch the mode. The command inside carries its own signature, so it is
	 * checked separately (a statement of the recovery key arrives in a reply that the old
	 * instance key no longer signs).
	 *
	 * @param string $route     poll or result.
	 * @param string $body      Request body.
	 * @param string $signature Signature of the body.
	 * @param bool   $force     Ignore that pull mode ended in between.
	 * @return array|WP_Error
	 */
	private static function request( $route, $body, $signature, $force = false, $wait = 0 ) {
		if ( ! $force && ! self::active() ) {
			return new WP_Error( 'lhc_mode', __( 'Polling mode was ended.', 'lighthouse-connector' ) );
		}
		$response = wp_remote_post(
			untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/' . $route,
			array(
				'timeout' => 30 + $wait,
				'headers' => array(
					'Content-Type'      => 'application/json',
					LHC_Rest::SIGNATURE => $signature,
				),
				'body'    => $body,
			)
		);
		if ( is_wp_error( $response ) ) {
			return new WP_Error( 'lhc_unreachable', __( 'Lighthouse is not reachable.', 'lighthouse-connector' ) );
		}
		$raw = (string) wp_remote_retrieve_body( $response );
		if ( 200 !== (int) wp_remote_retrieve_response_code( $response ) ) {
			return new WP_Error( 'lhc_rejected', __( 'Lighthouse rejected the request.', 'lighthouse-connector' ) );
		}
		$answer = json_decode( $raw, true );
		if ( ! is_array( $answer ) || (string) ( isset( $answer['site'] ) ? $answer['site'] : '' ) !== (string) LHC_State::value( 'site_id' ) ) {
			return new WP_Error( 'lhc_answer', __( 'The answer from Lighthouse is invalid.', 'lighthouse-connector' ) );
		}
		LHC_State::update( array( 'last_contact' => time() ) );
		if ( LHC_Crypto::verify( $raw, (string) wp_remote_retrieve_header( $response, LHC_Rest::SIGNATURE ), (string) LHC_State::value( 'instance_key' ) ) ) {
			if ( isset( $answer['mode'] ) && in_array( $answer['mode'], array( 'push', 'pull' ), true ) ) {
				self::set_mode( $answer['mode'] );
			}
			if ( isset( $answer['recovery'] ) && is_array( $answer['recovery'] ) && LHC_State::is_primary() ) {
				LHC_Recovery::set( $answer['recovery'] );
			}
			if ( isset( $answer['catalog'] ) && 'poll' === $route ) {
				LHC_Updates::stamp_seen( (string) $answer['catalog'] );
			}
			if ( 'poll' === $route ) {
				self::$session = isset( $answer['session'] ) ? max( 0, min( 900, (int) $answer['session'] ) ) : 0;
			}
		}
		return $answer;
	}
}
