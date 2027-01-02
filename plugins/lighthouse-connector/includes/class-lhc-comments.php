<?php
/**
 * Comments of the site, moderated from Lighthouse.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Lists, moderates, edits and answers comments. Runs only inside a verified command of the paired
 * Lighthouse instance with the capability "content". It works on the stored comments directly, so
 * they can be cleared away even where comments are switched off. Nothing here sends an e-mail.
 */
class LHC_Comments {

	// Kinds of comments people write; entries plugins keep in the same table are left alone.
	const TYPES = array( '', 'comment', 'pingback', 'trackback', 'review' );

	const STATUSES = array(
		'hold'    => '0',
		'approve' => '1',
		'spam'    => 'spam',
		'trash'   => 'trash',
	);

	const MAX_IDS = 200;

	// Length of a text in the list; the dialog reads a longer one in full.
	const LIST_TEXT = 2000;

	const MAX_TEXT = 65000;

	/**
	 * Number of comments by status.
	 *
	 * @return array{hold:int,approve:int,spam:int,trash:int}
	 */
	public static function counts() {
		global $wpdb;
		$out  = array_fill_keys( array_keys( self::STATUSES ), 0 );
		$keys = array_flip( self::STATUSES );
		$rows = $wpdb->get_results( // phpcs:ignore WordPress.DB.DirectDatabaseQuery -- the counts of WordPress include entries of plugins.
			$wpdb->prepare(
				"SELECT comment_approved AS status, COUNT(*) AS n FROM {$wpdb->comments} WHERE comment_type IN (" . implode( ',', array_fill( 0, count( self::TYPES ), '%s' ) ) . ') GROUP BY comment_approved', // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- placeholders only.
				self::TYPES
			)
		);
		foreach ( (array) $rows as $row ) {
			if ( isset( $keys[ $row->status ] ) ) {
				$out[ $keys[ $row->status ] ] = (int) $row->n;
			}
		}
		return $out;
	}

	/**
	 * The comments of the site in numbers, and whether new ones are accepted.
	 *
	 * @return array
	 */
	public static function summary() {
		global $wpdb;
		$types = array();
		foreach ( get_post_types( array( 'public' => true ) ) as $type ) {
			if ( 'attachment' !== $type && post_type_supports( $type, 'comments' ) ) {
				$types[] = $type;
			}
		}
		$open = 0;
		if ( $types ) {
			$open = (int) $wpdb->get_var( // phpcs:ignore WordPress.DB.DirectDatabaseQuery -- a plain count.
				$wpdb->prepare(
					"SELECT COUNT(*) FROM {$wpdb->posts} WHERE comment_status = 'open' AND post_status = 'publish' AND post_type IN (" . implode( ',', array_fill( 0, count( $types ), '%s' ) ) . ')', // phpcs:ignore WordPress.DB.PreparedSQL.NotPrepared -- placeholders only.
					$types
				)
			);
		}
		$off = LHC_Features::is_on( 'comments' );
		return array_merge(
			self::counts(),
			array(
				'off'        => $off,
				// Published entries that take comments, and whether new entries do.
				'open_posts' => $off ? 0 : $open,
				'default'    => ! $off && 'open' === get_option( 'default_comment_status' ),
			)
		);
	}

	/**
	 * A comment by its number, if it is one of the kinds handled here.
	 *
	 * @param mixed $id Number.
	 * @return WP_Comment|null
	 */
	private static function find( $id ) {
		$comment = is_numeric( $id ) && (int) $id > 0 ? get_comment( (int) $id ) : null;
		return $comment instanceof WP_Comment && in_array( (string) $comment->comment_type, self::TYPES, true ) ? $comment : null;
	}

	/**
	 * A comment as Lighthouse shows it.
	 *
	 * @param WP_Comment $comment Comment.
	 * @param int        $limit   Length of the text, 0 for all of it.
	 * @return array
	 */
	private static function row( $comment, $limit = 0 ) {
		$status = array_search( (string) $comment->comment_approved, self::STATUSES, true );
		$post   = get_post( (int) $comment->comment_post_ID );
		$parent = (int) $comment->comment_parent ? get_comment( (int) $comment->comment_parent ) : null;
		$text   = (string) $comment->comment_content;
		$cut    = $limit > 0 && mb_strlen( $text ) > $limit;
		$type   = (string) $comment->comment_type;
		return array(
			'id'         => (int) $comment->comment_ID,
			'type'       => '' === $type ? 'comment' : $type,
			'status'     => false === $status ? 'trash' : $status,
			'author'     => (string) $comment->comment_author,
			'email'      => (string) $comment->comment_author_email,
			'url'        => (string) $comment->comment_author_url,
			'ip'         => (string) $comment->comment_author_IP,
			'registered' => (int) $comment->user_id > 0,
			'date'       => mysql_to_rfc3339( $comment->comment_date ),
			'content'    => $cut ? mb_substr( $text, 0, $limit ) : $text,
			'cut'        => $cut,
			'post'       => $post ? (string) $post->post_title : '',
			'post_id'    => $post ? (int) $post->ID : 0,
			'post_type'  => $post ? (string) $post->post_type : '',
			'link'       => $post && 'publish' === $post->post_status ? (string) get_comment_link( $comment ) : '',
			'parent'     => $parent ? (int) $parent->comment_ID : 0,
			'parent_by'  => $parent ? (string) $parent->comment_author : '',
		);
	}

	/**
	 * Lists comments, the newest first.
	 *
	 * @param array $args Arguments: status, search, page, per_page.
	 * @return array|WP_Error
	 */
	public static function listing( array $args ) {
		$status = isset( $args['status'] ) && is_string( $args['status'] ) ? $args['status'] : '';
		if ( '' !== $status && ! isset( self::STATUSES[ $status ] ) ) {
			return new WP_Error( 'lhc_args', __( 'Unknown status of a comment.', 'lighthouse-connector' ) );
		}
		$per  = isset( $args['per_page'] ) && is_numeric( $args['per_page'] ) ? max( 1, min( 100, (int) $args['per_page'] ) ) : 50;
		$page = isset( $args['page'] ) && is_numeric( $args['page'] ) ? max( 1, (int) $args['page'] ) : 1;
		$find = isset( $args['search'] ) && is_string( $args['search'] ) ? mb_substr( trim( $args['search'] ), 0, 200 ) : '';

		$query = new WP_Comment_Query();
		$items = $query->query(
			array(
				// Without a status everything but spam and trash, like the backend.
				'status'        => '' === $status ? 'all' : $status,
				'type__in'      => array( 'comment', 'pings', 'review' ),
				'search'        => $find,
				'number'        => $per,
				'offset'        => ( $page - 1 ) * $per,
				'orderby'       => 'comment_date_gmt',
				'order'         => 'DESC',
				'no_found_rows' => false,
			)
		);
		$out   = array();
		foreach ( $items as $comment ) {
			$out[] = self::row( $comment, self::LIST_TEXT );
		}
		return array(
			'items'   => $out,
			'total'   => (int) $query->found_comments,
			'pages'   => (int) $query->max_num_pages,
			'summary' => self::summary(),
			// Without a trash WordPress deletes at once.
			'trash'   => (bool) EMPTY_TRASH_DAYS,
		);
	}

	/**
	 * One comment with its whole text.
	 *
	 * @param array $args Arguments: id.
	 * @return array|WP_Error
	 */
	public static function get( array $args ) {
		$comment = self::find( isset( $args['id'] ) ? $args['id'] : 0 );
		return $comment ? self::row( $comment ) : self::gone();
	}

	/**
	 * The error for a comment that is no longer there.
	 *
	 * @return WP_Error
	 */
	private static function gone() {
		return new WP_Error( 'lhc_missing', __( 'The comment no longer exists on the site.', 'lighthouse-connector' ) );
	}

	/**
	 * Keeps WordPress from sending e-mails about comments while something is changed here.
	 *
	 * @param callable $work What to do.
	 * @return mixed
	 */
	private static function quietly( $work ) {
		add_filter( 'notify_post_author', '__return_false', 9999 );
		add_filter( 'notify_moderator', '__return_false', 9999 );
		try {
			return $work();
		} finally {
			remove_filter( 'notify_post_author', '__return_false', 9999 );
			remove_filter( 'notify_moderator', '__return_false', 9999 );
		}
	}

	/**
	 * Moves comments to another status or deletes them for good.
	 *
	 * @param array $args Arguments: ids, to.
	 * @return array|WP_Error
	 */
	public static function set( array $args ) {
		$to  = isset( $args['to'] ) && is_string( $args['to'] ) ? $args['to'] : '';
		$ids = isset( $args['ids'] ) && is_array( $args['ids'] ) ? array_values( array_unique( array_filter( array_map( 'intval', array_filter( $args['ids'], 'is_numeric' ) ) ) ) ) : array();
		if ( ! in_array( $to, array( 'approve', 'hold', 'spam', 'trash', 'restore', 'delete' ), true ) || ! $ids || count( $ids ) > self::MAX_IDS ) {
			return new WP_Error( 'lhc_args', __( 'The choice of comments is not valid.', 'lighthouse-connector' ) );
		}
		if ( 'trash' === $to && ! EMPTY_TRASH_DAYS ) {
			return new WP_Error( 'lhc_args', __( 'This site has no trash; comments can only be deleted for good.', 'lighthouse-connector' ) );
		}
		return self::quietly(
			function () use ( $ids, $to ) {
				$done   = 0;
				$failed = 0;
				foreach ( $ids as $id ) {
					$comment = self::find( $id );
					if ( $comment && self::move( $comment, $to ) ) {
						++$done;
					} else {
						++$failed;
					}
				}
				if ( ! $done ) {
					return 1 === count( $ids ) ? self::gone() : new WP_Error( 'lhc_missing', __( 'None of the comments could be changed.', 'lighthouse-connector' ) );
				}
				return self::done( $done, $failed );
			}
		);
	}

	/**
	 * Moves one comment.
	 *
	 * @param WP_Comment $comment Comment.
	 * @param string     $to      Target.
	 * @return bool
	 */
	private static function move( $comment, $to ) {
		$id  = (int) $comment->comment_ID;
		$now = (string) $comment->comment_approved;
		if ( 'delete' === $to ) {
			return (bool) wp_delete_comment( $id, true );
		}
		if ( 'restore' === $to ) {
			if ( 'trash' === $now ) {
				return (bool) wp_untrash_comment( $id );
			}
			return 'spam' === $now ? (bool) wp_unspam_comment( $id ) : true;
		}
		if ( self::STATUSES[ $to ] === $now ) {
			return true;
		}
		// Out of trash or spam first, so that WordPress forgets what it noted for the way back.
		if ( 'trash' === $now ) {
			wp_untrash_comment( $id );
		} elseif ( 'spam' === $now ) {
			wp_unspam_comment( $id );
		}
		if ( 'trash' === $to ) {
			return (bool) wp_trash_comment( $id );
		}
		if ( 'spam' === $to ) {
			return (bool) wp_spam_comment( $id );
		}
		$fresh = get_comment( $id );
		return $fresh && self::STATUSES[ $to ] === (string) $fresh->comment_approved ? true : true === wp_set_comment_status( $id, $to );
	}

	/**
	 * Deletes everything in the spam or the trash, as far as the time of one request goes.
	 *
	 * @param array $args Arguments: status.
	 * @return array|WP_Error
	 */
	public static function clear( array $args ) {
		$status = isset( $args['status'] ) && is_string( $args['status'] ) ? $args['status'] : '';
		if ( 'spam' !== $status && 'trash' !== $status ) {
			return new WP_Error( 'lhc_args', __( 'Only the spam and the trash can be emptied.', 'lighthouse-connector' ) );
		}
		return self::quietly(
			function () use ( $status ) {
				$until  = microtime( true ) + 15;
				$done   = 0;
				$failed = array();
				do {
					$ids = get_comments(
						array(
							'status'          => $status,
							'type__in'        => array( 'comment', 'pings', 'review' ),
							'fields'          => 'ids',
							'number'          => 100,
							'orderby'         => 'comment_ID',
							'order'           => 'ASC',
							'comment__not_in' => $failed,
						)
					);
					foreach ( $ids as $id ) {
						if ( wp_delete_comment( (int) $id, true ) ) {
							++$done;
						} else {
							$failed[] = (int) $id;
						}
						if ( microtime( true ) > $until ) {
							break 2;
						}
					}
				} while ( $ids );
				return self::done( $done, count( $failed ) );
			}
		);
	}

	/**
	 * The answer to a change: how many comments it reached, and the new numbers.
	 *
	 * @param int $done   Number of changed comments.
	 * @param int $failed Number of those that were not.
	 * @return array
	 */
	private static function done( $done, $failed = 0 ) {
		return array(
			'done'    => $done,
			'failed'  => $failed,
			'summary' => self::summary(),
		);
	}

	/**
	 * The text of a comment from a request: the mark-up WordPress allows to visitors, nothing else.
	 *
	 * @param array $args Arguments.
	 * @return string|WP_Error
	 */
	private static function text_arg( array $args ) {
		$text = isset( $args['content'] ) && is_string( $args['content'] ) ? trim( $args['content'] ) : '';
		if ( strlen( $text ) > self::MAX_TEXT ) {
			return new WP_Error( 'lhc_args', __( 'The text of the comment is too long.', 'lighthouse-connector' ) );
		}
		$text = trim( wp_kses( $text, 'pre_comment_content' ) );
		return '' === $text ? new WP_Error( 'lhc_args', __( 'The text of the comment is missing.', 'lighthouse-connector' ) ) : $text;
	}

	/**
	 * Saves text and author of a comment.
	 *
	 * @param array $args Arguments: id, content, author, email, url.
	 * @return array|WP_Error
	 */
	public static function save( array $args ) {
		$comment = self::find( isset( $args['id'] ) ? $args['id'] : 0 );
		if ( ! $comment ) {
			return self::gone();
		}
		$text = self::text_arg( $args );
		if ( is_wp_error( $text ) ) {
			return $text;
		}
		$data = array(
			'comment_ID'      => (int) $comment->comment_ID,
			'comment_content' => $text,
		);
		if ( isset( $args['author'] ) && is_string( $args['author'] ) ) {
			$data['comment_author'] = mb_substr( sanitize_text_field( $args['author'] ), 0, 245 );
		}
		if ( isset( $args['email'] ) && is_string( $args['email'] ) ) {
			$email = trim( $args['email'] );
			if ( '' !== $email && ! is_email( $email ) ) {
				return new WP_Error( 'lhc_args', __( 'The e-mail address is not valid.', 'lighthouse-connector' ) );
			}
			$data['comment_author_email'] = $email;
		}
		if ( isset( $args['url'] ) && is_string( $args['url'] ) ) {
			$data['comment_author_url'] = substr( esc_url_raw( trim( $args['url'] ), array( 'http', 'https' ) ), 0, 200 );
		}
		$saved = self::quietly(
			static function () use ( $data ) {
				return wp_update_comment( wp_slash( $data ), true );
			}
		);
		if ( is_wp_error( $saved ) ) {
			return $saved;
		}
		return array( 'item' => self::row( get_comment( $comment->comment_ID ) ) );
	}

	/**
	 * Users an answer can come from: those who may write posts, without the technical users.
	 *
	 * @param string $search Part of the name.
	 * @param int    $number At most this many.
	 * @return array
	 */
	private static function authors_query( $search, $number ) {
		$query = array(
			'capability' => 'edit_posts',
			'exclude'    => LHC_Tech_User::ids(), // phpcs:ignore WordPressVIPMinimum.Performance.WPQueryParams.PostNotIn_exclude -- a few accounts.
			'orderby'    => 'display_name',
			'number'     => $number,
		);
		if ( '' !== $search ) {
			$query['search']         = '*' . $search . '*';
			$query['search_columns'] = array( 'user_login', 'user_nicename', 'display_name' );
		}
		return get_users( $query );
	}

	/**
	 * Lists the users an answer can come from.
	 *
	 * @param array $args Arguments: search.
	 * @return array
	 */
	public static function authors( array $args ) {
		$search = isset( $args['search'] ) && is_string( $args['search'] ) ? mb_substr( trim( $args['search'] ), 0, 100 ) : '';
		$out    = array();
		foreach ( self::authors_query( $search, 100 ) as $user ) {
			$out[] = array(
				'id'   => (int) $user->ID,
				'name' => (string) $user->display_name,
			);
		}
		return array( 'items' => $out );
	}

	/**
	 * Answers a comment in the name of a user of the site. A comment that waits is approved with it.
	 *
	 * @param array $args Arguments: id, content, user.
	 * @return array|WP_Error
	 */
	public static function reply( array $args ) {
		$comment = self::find( isset( $args['id'] ) ? $args['id'] : 0 );
		if ( ! $comment ) {
			return self::gone();
		}
		if ( ! in_array( (string) $comment->comment_approved, array( '0', '1' ), true ) ) {
			return new WP_Error( 'lhc_args', __( 'Comments in the spam or the trash cannot be answered.', 'lighthouse-connector' ) );
		}
		$post = get_post( (int) $comment->comment_post_ID );
		if ( ! $post || in_array( $post->post_status, array( 'trash', 'draft', 'pending', 'auto-draft' ), true ) ) {
			return new WP_Error( 'lhc_missing', __( 'The entry no longer exists on the site.', 'lighthouse-connector' ) );
		}
		$text = self::text_arg( $args );
		if ( is_wp_error( $text ) ) {
			return $text;
		}
		$user = isset( $args['user'] ) && is_numeric( $args['user'] ) ? get_userdata( (int) $args['user'] ) : false;
		if ( ! $user || in_array( (int) $user->ID, LHC_Tech_User::ids(), true ) || ! user_can( $user, 'edit_posts' ) ) {
			return new WP_Error( 'lhc_args', __( 'Choose a user of the site who may write posts.', 'lighthouse-connector' ) );
		}
		return self::quietly(
			static function () use ( $comment, $post, $text, $user ) {
				$approved = false;
				if ( '0' === (string) $comment->comment_approved ) {
					$approved = true === wp_set_comment_status( (int) $comment->comment_ID, 'approve' );
				}
				$id = wp_insert_comment(
					wp_slash(
						array(
							'comment_post_ID'      => (int) $post->ID,
							'comment_parent'       => (int) $comment->comment_ID,
							'comment_type'         => 'comment',
							'comment_author'       => (string) $user->display_name,
							'comment_author_email' => (string) $user->user_email,
							'comment_author_url'   => (string) $user->user_url,
							'comment_content'      => $text,
							'comment_approved'     => 1,
							'user_id'              => (int) $user->ID,
						)
					)
				);
				if ( ! $id ) {
					return new WP_Error( 'lhc_rejected', __( 'WordPress rejected the request.', 'lighthouse-connector' ) );
				}
				return array(
					'id'       => (int) $id,
					'by'       => (string) $user->display_name,
					'approved' => $approved,
					'summary'  => self::summary(),
				);
			}
		);
	}
}
