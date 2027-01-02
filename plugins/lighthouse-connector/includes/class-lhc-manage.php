<?php
/**
 * Standard management: pages, posts, comments, media and users.
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

/**
 * Lets Lighthouse manage content and users of this site. Wherever possible the work goes
 * through the REST API of WordPress itself, dispatched inside this request as the technical
 * user, so validation, hooks and revisions behave exactly as in the backend.
 * Nothing here sends an e-mail unless the command asks for it explicitly.
 */
class LHC_Manage {

	const THUMB_LIMIT  = 61440;
	const THUMB_BUDGET = 1572864;
	const TREE_PAGES   = 10;

	/**
	 * Commands handled here.
	 *
	 * @return array<string,string> Command name => capability.
	 */
	public static function commands() {
		return array(
			'content.list'     => 'content',
			'content.get'      => 'content',
			'content.save'     => 'content',
			'content.trash'    => 'content',
			'content.restore'  => 'content',
			'content.delete'   => 'content',
			'media.list'       => 'content',
			'media.upload'     => 'content',
			'media.update'     => 'content',
			'media.delete'     => 'content',
			'media.usage'      => 'content',
			'users.list'       => 'users',
			'users.create'     => 'users',
			'users.update'     => 'users',
			'users.delete'     => 'users',
			'users.reset'      => 'users',
			'users.logout'     => 'users',
			// Roles and capabilities: whoever may manage users may also shape their roles.
			'roles.list'       => 'users',
			'roles.save'       => 'users',
			'roles.create'     => 'users',
			'roles.delete'     => 'users',
			'roles.cap_add'    => 'users',
			'roles.cap_remove' => 'users',
			// Menus of the site and the locations of the theme are part of its content.
			'menus.list'       => 'content',
			'menus.get'        => 'content',
			'menus.save'       => 'content',
			'menus.delete'     => 'content',
			'menus.locations'  => 'content',
			'menus.search'     => 'content',
			// Comments are content as well.
			'comments.list'    => 'content',
			'comments.get'     => 'content',
			'comments.set'     => 'content',
			'comments.clear'   => 'content',
			'comments.save'    => 'content',
			'comments.reply'   => 'content',
			'comments.authors' => 'content',
		);
	}

	/**
	 * Lists comments: see LHC_Comments.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_list( array $args ) {
		return LHC_Comments::listing( $args );
	}

	/**
	 * Reads one comment.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_get( array $args ) {
		return LHC_Comments::get( $args );
	}

	/**
	 * Moves comments to another status or deletes them.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_set( array $args ) {
		return LHC_Comments::set( $args );
	}

	/**
	 * Empties the spam or the trash.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_clear( array $args ) {
		return LHC_Comments::clear( $args );
	}

	/**
	 * Saves a comment.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_save( array $args ) {
		return LHC_Comments::save( $args );
	}

	/**
	 * Answers a comment.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_reply( array $args ) {
		return LHC_Comments::reply( $args );
	}

	/**
	 * Lists the users an answer can come from.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function comments_authors( array $args ) {
		return LHC_Comments::authors( $args );
	}

	/**
	 * Menus: see LHC_Navigation.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function menus_list( array $args ) {
		return LHC_Navigation::listing();
	}

	/**
	 * Reads one menu.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function menus_get( array $args ) {
		return LHC_Navigation::get( $args );
	}

	/**
	 * Saves a menu.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function menus_save( array $args ) {
		return LHC_Navigation::save( $args );
	}

	/**
	 * Deletes a menu.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function menus_delete( array $args ) {
		return LHC_Navigation::delete( $args );
	}

	/**
	 * Assigns menus to the locations of the theme.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function menus_locations( array $args ) {
		return LHC_Navigation::locations( $args );
	}

	/**
	 * Finds content for menu entries.
	 *
	 * @param array $args Arguments.
	 * @return array|WP_Error
	 */
	private static function menus_search( array $args ) {
		return LHC_Navigation::search( $args );
	}

	/**
	 * Executes a command.
	 *
	 * @param string $command Command name.
	 * @param array  $args    Arguments.
	 * @return array|WP_Error
	 */
	public static function run( $command, array $args ) {
		$actor = LHC_Tech_User::ensure();
		if ( is_wp_error( $actor ) || ! $actor ) {
			return new WP_Error( 'lhc_user', __( 'The technical user could not be created.', 'lighthouse-connector' ) );
		}
		$previous = get_current_user_id();
		wp_set_current_user( $actor );
		// Changes made from Lighthouse never send e-mails on their own.
		add_filter( 'send_email_change_email', '__return_false', 999 );
		add_filter( 'send_password_change_email', '__return_false', 999 );

		$known  = self::commands();
		$method = str_replace( '.', '_', $command );
		$result = isset( $known[ $command ] ) ? self::$method( $args ) : new WP_Error( 'lhc_unknown', __( 'Unknown command.', 'lighthouse-connector' ) );

		remove_filter( 'send_email_change_email', '__return_false', 999 );
		remove_filter( 'send_password_change_email', '__return_false', 999 );
		wp_set_current_user( $previous );
		return $result;
	}

	/**
	 * Dispatches a request to the REST API of this site.
	 *
	 * @param string $method HTTP method.
	 * @param string $route  Route, for example /wp/v2/pages.
	 * @param array  $params Parameters.
	 * @return WP_REST_Response|WP_Error
	 */
	private static function rest( $method, $route, array $params = array() ) {
		$request = new WP_REST_Request( $method, $route );
		if ( 'GET' === $method || 'DELETE' === $method ) {
			$request->set_query_params( $params );
		} else {
			$request->set_body_params( $params );
		}
		$response = rest_do_request( $request );
		if ( $response->is_error() ) {
			$error = $response->as_error();
			$text  = wp_strip_all_tags( $error->get_error_message() );
			$data  = $error->get_error_data();
			if ( is_array( $data ) && ! empty( $data['params'] ) && is_array( $data['params'] ) ) {
				$text = wp_strip_all_tags( implode( ' ', array_map( 'strval', $data['params'] ) ) );
			}
			if ( 404 === $response->get_status() ) {
				return new WP_Error( 'lhc_missing', __( 'The entry no longer exists on the site.', 'lighthouse-connector' ) );
			}
			return new WP_Error( 'lhc_rejected', '' !== $text ? $text : __( 'WordPress rejected the request.', 'lighthouse-connector' ) );
		}
		return $response;
	}

	/**
	 * Data of a REST response as plain arrays.
	 *
	 * @param WP_REST_Response $response Response.
	 * @return array
	 */
	private static function data( $response ) {
		$data = rest_get_server()->response_to_data( $response, false );
		return is_array( $data ) ? $data : array();
	}

	/**
	 * Paging information of a list response.
	 *
	 * @param WP_REST_Response $response Response.
	 * @return array{total:int,pages:int}
	 */
	private static function paging( $response ) {
		$headers = $response->get_headers();
		return array(
			'total' => isset( $headers['X-WP-Total'] ) ? (int) $headers['X-WP-Total'] : 0,
			'pages' => isset( $headers['X-WP-TotalPages'] ) ? (int) $headers['X-WP-TotalPages'] : 0,
		);
	}

	/**
	 * Integer argument within bounds.
	 *
	 * @param array  $args    Arguments.
	 * @param string $key     Key.
	 * @param int    $default Default.
	 * @param int    $min     Lower bound.
	 * @param int    $max     Upper bound.
	 * @return int
	 */
	private static function int_arg( array $args, $key, $default, $min, $max ) {
		$value = isset( $args[ $key ] ) && is_numeric( $args[ $key ] ) ? (int) $args[ $key ] : $default;
		return max( $min, min( $max, $value ) );
	}

	/**
	 * String argument.
	 *
	 * @param array  $args Arguments.
	 * @param string $key  Key.
	 * @return string
	 */
	private static function str_arg( array $args, $key ) {
		return isset( $args[ $key ] ) && is_scalar( $args[ $key ] ) ? (string) $args[ $key ] : '';
	}

	/**
	 * Raw value of a REST field that comes as raw/rendered pair in the edit context.
	 *
	 * @param mixed $field Field.
	 * @return string
	 */
	private static function raw( $field ) {
		if ( is_array( $field ) ) {
			return isset( $field['raw'] ) ? (string) $field['raw'] : ( isset( $field['rendered'] ) ? (string) $field['rendered'] : '' );
		}
		return is_scalar( $field ) ? (string) $field : '';
	}

	/* ---------------------------------------------------------------- content */

	/**
	 * REST base of a content type. Only pages and posts are managed.
	 *
	 * @param string $type Post type.
	 * @return string Empty for other types.
	 */
	private static function base_of( $type ) {
		$bases = array(
			'page' => 'pages',
			'post' => 'posts',
		);
		return isset( $bases[ $type ] ) ? $bases[ $type ] : '';
	}

	/**
	 * Route of an existing page or post.
	 *
	 * @param array $args Arguments with id.
	 * @return string|WP_Error
	 */
	private static function content_route( array $args ) {
		$id   = self::int_arg( $args, 'id', 0, 0, PHP_INT_MAX );
		$post = $id ? get_post( $id ) : null;
		$base = $post ? self::base_of( $post->post_type ) : '';
		if ( '' === $base ) {
			return new WP_Error( 'lhc_missing', __( 'The entry no longer exists on the site.', 'lighthouse-connector' ) );
		}
		return '/wp/v2/' . $base . '/' . $id;
	}

	/**
	 * Short form of a page or post for lists.
	 *
	 * @param array $item REST data.
	 * @return array
	 */
	private static function content_row( array $item ) {
		$author = isset( $item['author'] ) ? get_userdata( (int) $item['author'] ) : null;
		return array(
			'id'           => (int) $item['id'],
			'type'         => isset( $item['type'] ) ? (string) $item['type'] : '',
			'title'        => isset( $item['title'] ) ? self::raw( $item['title'] ) : '',
			'status'       => isset( $item['status'] ) ? (string) $item['status'] : '',
			'slug'         => isset( $item['slug'] ) ? (string) $item['slug'] : '',
			'link'         => isset( $item['link'] ) ? (string) $item['link'] : '',
			'date'         => isset( $item['date'] ) ? (string) $item['date'] : '',
			'modified'     => isset( $item['modified'] ) ? (string) $item['modified'] : '',
			'modified_gmt' => isset( $item['modified_gmt'] ) ? (string) $item['modified_gmt'] : '',
			'parent'       => isset( $item['parent'] ) ? (int) $item['parent'] : 0,
			'order'        => isset( $item['menu_order'] ) ? (int) $item['menu_order'] : 0,
			'author'       => $author ? $author->display_name : '',
		);
	}

	/**
	 * Full form of a page or post for editing.
	 *
	 * @param array $item REST data.
	 * @return array
	 */
	private static function content_full( array $item ) {
		$row            = self::content_row( $item );
		$row['content'] = isset( $item['content'] ) ? self::raw( $item['content'] ) : '';
		$row['excerpt'] = isset( $item['excerpt'] ) ? self::raw( $item['excerpt'] ) : '';
		$row['blocks']  = function_exists( 'has_blocks' ) && has_blocks( $row['content'] );
		$row['media']   = self::media_of( (int) $row['id'] );
		return $row;
	}

	/**
	 * IDs of the media files a page or post uses, with the way it uses them.
	 *
	 * @param WP_Post $post Page or post.
	 * @return array<int,string> Attachment ID => featured|content.
	 */
	private static function media_ids_of( $post ) {
		$content = (string) $post->post_content;
		$ids     = array();
		if ( preg_match_all( '/wp-image-(\d+)/', $content, $m ) ) {
			$ids = array_merge( $ids, $m[1] );
		}
		// Blocks name their file in the attributes.
		if ( preg_match_all( '/<!--\s+wp:[a-z0-9\/-]+\s+(\{.*?\})\s+\/?-->/s', $content, $m ) ) {
			foreach ( $m[1] as $json ) {
				$attrs = json_decode( $json, true );
				if ( ! is_array( $attrs ) ) {
					continue;
				}
				foreach ( array( 'id', 'mediaId' ) as $key ) {
					if ( isset( $attrs[ $key ] ) && is_numeric( $attrs[ $key ] ) ) {
						$ids[] = $attrs[ $key ];
					}
				}
				if ( isset( $attrs['ids'] ) && is_array( $attrs['ids'] ) ) {
					$ids = array_merge( $ids, array_filter( $attrs['ids'], 'is_numeric' ) );
				}
			}
		}
		if ( preg_match_all( '/\[gallery[^\]]*\bids=["\']([\d,\s]+)["\']/', $content, $m ) ) {
			foreach ( $m[1] as $list ) {
				$ids = array_merge( $ids, preg_split( '/[\s,]+/', trim( $list ) ) );
			}
		}
		// Files linked by their address only.
		$uploads = wp_upload_dir( null, false );
		$base    = isset( $uploads['baseurl'] ) ? (string) $uploads['baseurl'] : '';
		if ( '' !== $base && preg_match_all( '#' . preg_quote( preg_replace( '#^https?:#', '', $base ), '#' ) . '/[^\s"\'<>)\]]+#', $content, $m ) ) {
			foreach ( array_slice( array_unique( $m[0] ), 0, 40 ) as $address ) {
				$found = attachment_url_to_postid( set_url_scheme( 'https:' . preg_replace( '/-\d+x\d+(\.[a-z0-9]+)$/i', '$1', $address ), wp_parse_url( $base, PHP_URL_SCHEME ) ) );
				if ( $found ) {
					$ids[] = $found;
				}
			}
		}
		$out   = array();
		$thumb = (int) get_post_thumbnail_id( $post->ID );
		if ( $thumb ) {
			$out[ $thumb ] = 'featured';
		}
		foreach ( $ids as $id ) {
			$id = (int) $id;
			if ( $id > 0 && ! isset( $out[ $id ] ) && 'attachment' === get_post_type( $id ) ) {
				$out[ $id ] = 'content';
			}
		}
		return $out;
	}

	/**
	 * The media files of a page or post with small previews.
	 *
	 * @param int $id Post ID.
	 * @return array
	 */
	private static function media_of( $id ) {
		$post = get_post( $id );
		if ( ! $post ) {
			return array();
		}
		$items  = array();
		$budget = self::THUMB_BUDGET / 2;
		foreach ( array_slice( self::media_ids_of( $post ), 0, 60, true ) as $media_id => $role ) {
			$file    = get_attached_file( $media_id );
			$thumb   = $budget > 0 ? self::thumb( $media_id ) : '';
			$budget -= strlen( $thumb );
			$items[] = array(
				'id'       => (int) $media_id,
				'title'    => get_the_title( $media_id ),
				'filename' => $file ? wp_basename( $file ) : '',
				'mime'     => (string) get_post_mime_type( $media_id ),
				'role'     => $role,
				'thumb'    => $thumb,
			);
		}
		return $items;
	}

	/**
	 * Lists pages or posts.
	 *
	 * @param array $args type, status, search, page, per_page.
	 * @return array|WP_Error
	 */
	private static function content_list( array $args ) {
		$type = self::str_arg( $args, 'type' );
		$base = self::base_of( $type );
		if ( '' === $base ) {
			return new WP_Error( 'lhc_args', __( 'Unknown content type.', 'lighthouse-connector' ) );
		}
		$status = self::str_arg( $args, 'status' );
		if ( ! in_array( $status, array( 'publish', 'future', 'draft', 'pending', 'private', 'trash' ), true ) ) {
			$status = 'any';
		}
		$params = array(
			'context'  => 'edit',
			'status'   => $status,
			'per_page' => self::int_arg( $args, 'per_page', 50, 1, 100 ),
			'page'     => self::int_arg( $args, 'page', 1, 1, 100000 ),
			'orderby'  => 'modified',
			'order'    => 'desc',
			'_fields'  => 'id,type,title,status,slug,link,date,modified,modified_gmt,parent,menu_order,author',
		);
		$search = trim( self::str_arg( $args, 'search' ) );
		if ( '' !== $search ) {
			$params['search'] = $search;
		}
		// The whole structure at once: pages in their order, so a list can show the hierarchy.
		$tree = ! empty( $args['tree'] ) && 'page' === $type && '' === $search;
		if ( $tree ) {
			$params['per_page'] = 100;
			$params['orderby']  = 'menu_order';
			$params['order']    = 'asc';
			$rows               = array();
			$response           = null;
			for ( $page = 1; $page <= self::TREE_PAGES; $page++ ) {
				$params['page'] = $page;
				$response       = self::rest( 'GET', '/wp/v2/' . $base, $params );
				if ( is_wp_error( $response ) ) {
					return $response;
				}
				$rows  = array_merge( $rows, array_values( self::data( $response ) ) );
				$pages = self::paging( $response );
				if ( $page >= (int) $pages['pages'] ) {
					break;
				}
			}
			$paging = array(
				'total' => isset( $pages['total'] ) ? (int) $pages['total'] : count( $rows ),
				'pages' => 1,
				'tree'  => true,
				'more'  => isset( $pages['pages'] ) && (int) $pages['pages'] > self::TREE_PAGES,
			);
		} else {
			$response = self::rest( 'GET', '/wp/v2/' . $base, $params );
			if ( is_wp_error( $response ) ) {
				return $response;
			}
			$rows   = array_values( self::data( $response ) );
			$paging = self::paging( $response );
		}
		$counts = wp_count_posts( $type );
		return array_merge(
			$paging,
			array(
				'items'  => array_map( array( __CLASS__, 'content_row' ), $rows ),
				'counts' => array(
					'publish' => isset( $counts->publish ) ? (int) $counts->publish : 0,
					'draft'   => isset( $counts->draft ) ? (int) $counts->draft : 0,
					'trash'   => isset( $counts->trash ) ? (int) $counts->trash : 0,
				),
			)
		);
	}

	/**
	 * Returns one page or post for editing.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function content_get( array $args ) {
		$route = self::content_route( $args );
		if ( is_wp_error( $route ) ) {
			return $route;
		}
		$response = self::rest( 'GET', $route, array( 'context' => 'edit' ) );
		return is_wp_error( $response ) ? $response : array( 'item' => self::content_full( self::data( $response ) ) );
	}

	/**
	 * Creates or changes a page or post.
	 *
	 * @param array $args id (0 for a new entry), type, title, content, excerpt, status, slug, base_modified.
	 * @return array|WP_Error
	 */
	private static function content_save( array $args ) {
		$id = self::int_arg( $args, 'id', 0, 0, PHP_INT_MAX );
		if ( $id ) {
			$route = self::content_route( $args );
			if ( is_wp_error( $route ) ) {
				return $route;
			}
			// Somebody may have edited the entry on the site since Lighthouse loaded it.
			$base     = self::str_arg( $args, 'base_modified' );
			$modified = get_post_datetime( $id, 'modified', 'gmt' );
			if ( '' !== $base && $modified && $modified->format( 'Y-m-d\TH:i:s' ) !== $base ) {
				return new WP_Error( 'lhc_conflict', __( 'The entry was changed on the site in the meantime. Please reload.', 'lighthouse-connector' ) );
			}
		} else {
			$base = self::base_of( self::str_arg( $args, 'type' ) );
			if ( '' === $base ) {
				return new WP_Error( 'lhc_args', __( 'Unknown content type.', 'lighthouse-connector' ) );
			}
			$route = '/wp/v2/' . $base;
		}

		$params = array();
		foreach ( array( 'title', 'content', 'excerpt', 'slug' ) as $key ) {
			if ( isset( $args[ $key ] ) && is_string( $args[ $key ] ) ) {
				$params[ $key ] = $args[ $key ];
			}
		}
		$status = self::str_arg( $args, 'status' );
		if ( '' !== $status ) {
			if ( ! in_array( $status, array( 'publish', 'draft', 'pending', 'private' ), true ) ) {
				return new WP_Error( 'lhc_args', __( 'Unknown status.', 'lighthouse-connector' ) );
			}
			$params['status'] = $status;
		}
		if ( ! $id && ( ! isset( $params['title'] ) || '' === trim( $params['title'] ) ) ) {
			return new WP_Error( 'lhc_args', __( 'The title is missing.', 'lighthouse-connector' ) );
		}
		$response = self::rest( 'POST', $route, $params );
		if ( is_wp_error( $response ) ) {
			return $response;
		}
		$saved = self::data( $response );
		// The answer of a write has no raw fields for every WordPress version; read the entry again.
		$fresh = self::content_get( array( 'id' => isset( $saved['id'] ) ? (int) $saved['id'] : 0 ) );
		if ( is_wp_error( $fresh ) ) {
			return $fresh;
		}
		$fresh['message'] = $id ? __( 'Saved.', 'lighthouse-connector' ) : __( 'Created.', 'lighthouse-connector' );
		return $fresh;
	}

	/**
	 * Moves a page or post to the trash.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function content_trash( array $args ) {
		$route = self::content_route( $args );
		if ( is_wp_error( $route ) ) {
			return $route;
		}
		$response = self::rest( 'DELETE', $route, array( 'force' => false ) );
		return is_wp_error( $response ) ? $response : array( 'message' => __( 'Moved to the trash.', 'lighthouse-connector' ) );
	}

	/**
	 * Takes a page or post out of the trash. WordPress restores it as a draft.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function content_restore( array $args ) {
		$route = self::content_route( $args );
		if ( is_wp_error( $route ) ) {
			return $route;
		}
		$id = self::int_arg( $args, 'id', 0, 0, PHP_INT_MAX );
		if ( 'trash' !== get_post_status( $id ) ) {
			return new WP_Error( 'lhc_state', __( 'The entry is not in the trash.', 'lighthouse-connector' ) );
		}
		if ( ! current_user_can( 'delete_post', $id ) || ! wp_untrash_post( $id ) ) {
			return new WP_Error( 'lhc_rejected', __( 'The entry could not be restored.', 'lighthouse-connector' ) );
		}
		return array(
			'message' => __( 'Restored.', 'lighthouse-connector' ),
			'status'  => (string) get_post_status( $id ),
		);
	}

	/**
	 * Deletes a page or post for good.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function content_delete( array $args ) {
		$route = self::content_route( $args );
		if ( is_wp_error( $route ) ) {
			return $route;
		}
		$response = self::rest( 'DELETE', $route, array( 'force' => true ) );
		return is_wp_error( $response ) ? $response : array( 'message' => __( 'Deleted permanently.', 'lighthouse-connector' ) );
	}

	/* ------------------------------------------------------------------ media */

	/**
	 * Small preview of an image as data URI, so Lighthouse can show it without loading
	 * anything from this site in the browser.
	 *
	 * @param int $id Attachment ID.
	 * @return string Data URI or an empty string.
	 */
	private static function thumb( $id ) {
		$file = get_attached_file( $id );
		$mime = (string) get_post_mime_type( $id );
		if ( ! $file || 0 !== strpos( $mime, 'image/' ) || 'image/svg+xml' === $mime ) {
			return '';
		}
		$meta = wp_get_attachment_metadata( $id );
		$path = $file;
		foreach ( array( 'thumbnail', 'medium' ) as $size ) {
			if ( isset( $meta['sizes'][ $size ]['file'] ) ) {
				$path = trailingslashit( dirname( $file ) ) . $meta['sizes'][ $size ]['file'];
				$mime = isset( $meta['sizes'][ $size ]['mime-type'] ) ? (string) $meta['sizes'][ $size ]['mime-type'] : $mime;
				break;
			}
		}
		if ( ! is_readable( $path ) || filesize( $path ) > self::THUMB_LIMIT ) {
			return '';
		}
		// phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents, WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode -- local file, preview only.
		return 'data:' . $mime . ';base64,' . base64_encode( (string) file_get_contents( $path ) );
	}

	/**
	 * Short form of a media file.
	 *
	 * @param array $item REST data.
	 * @return array
	 */
	private static function media_row( array $item ) {
		$id     = (int) $item['id'];
		$file   = get_attached_file( $id );
		$detail = isset( $item['media_details'] ) && is_array( $item['media_details'] ) ? $item['media_details'] : array();
		$size   = isset( $detail['filesize'] ) ? (int) $detail['filesize'] : 0;
		if ( ! $size && $file && is_readable( $file ) ) {
			$size = (int) filesize( $file );
		}
		$parent = ! empty( $item['post'] ) ? get_post( (int) $item['post'] ) : null;
		return array(
			'id'       => $id,
			'title'    => isset( $item['title'] ) ? self::raw( $item['title'] ) : '',
			'filename' => $file ? wp_basename( $file ) : '',
			'mime'     => isset( $item['mime_type'] ) ? (string) $item['mime_type'] : '',
			'url'      => isset( $item['source_url'] ) ? (string) $item['source_url'] : '',
			'alt'      => isset( $item['alt_text'] ) ? (string) $item['alt_text'] : '',
			'caption'  => isset( $item['caption'] ) ? self::raw( $item['caption'] ) : '',
			'date'     => isset( $item['date'] ) ? (string) $item['date'] : '',
			'size'     => $size,
			'width'    => isset( $detail['width'] ) ? (int) $detail['width'] : 0,
			'height'   => isset( $detail['height'] ) ? (int) $detail['height'] : 0,
			'used_in'  => $parent ? $parent->post_title : '',
		);
	}

	/**
	 * Lists media files with small previews.
	 *
	 * @param array $args search, page, per_page, include.
	 * @return array|WP_Error
	 */
	private static function media_list( array $args ) {
		$params = array(
			'context'  => 'edit',
			'per_page' => self::int_arg( $args, 'per_page', 24, 1, 60 ),
			'page'     => self::int_arg( $args, 'page', 1, 1, 100000 ),
			'orderby'  => 'date',
			'order'    => 'desc',
		);
		$search = trim( self::str_arg( $args, 'search' ) );
		if ( '' !== $search ) {
			$params['search'] = $search;
		}
		// A single file by its ID.
		$include = self::int_arg( $args, 'include', 0, 0, PHP_INT_MAX );
		if ( $include ) {
			$params['include'] = array( $include );
		}
		$response = self::rest( 'GET', '/wp/v2/media', $params );
		if ( is_wp_error( $response ) ) {
			return $response;
		}
		$items  = array();
		$budget = self::THUMB_BUDGET;
		foreach ( array_values( self::data( $response ) ) as $item ) {
			$row          = self::media_row( $item );
			$thumb        = $budget > 0 ? self::thumb( $row['id'] ) : '';
			$budget      -= strlen( $thumb );
			$row['thumb'] = $thumb;
			$items[]      = $row;
		}
		return array_merge(
			self::paging( $response ),
			array(
				'items'      => $items,
				'max_upload' => (int) wp_max_upload_size(),
			)
		);
	}

	/**
	 * Adds a file to the media library. The file is fetched from Lighthouse and checked
	 * against the size and hash named in the signed command.
	 *
	 * @param array $args name, title, alt, sha256, size, download_url.
	 * @return array|WP_Error
	 */
	private static function media_upload( array $args ) {
		$name = sanitize_file_name( self::str_arg( $args, 'name' ) );
		$url  = self::str_arg( $args, 'download_url' );
		$size = self::int_arg( $args, 'size', 0, 0, PHP_INT_MAX );
		$hash = strtolower( self::str_arg( $args, 'sha256' ) );
		if ( '' === $name || '' === $url || ! $size || ! preg_match( '/^[a-f0-9]{64}$/', $hash ) ) {
			return new WP_Error( 'lhc_args', __( 'The command is incomplete.', 'lighthouse-connector' ) );
		}
		if ( ! current_user_can( 'upload_files' ) ) {
			return new WP_Error( 'lhc_rejected', __( 'Uploads are not allowed on this site.', 'lighthouse-connector' ) );
		}
		$base = untrailingslashit( (string) LHC_State::value( 'url' ) ) . '/connector/v1/transfer/';
		if ( 0 !== strpos( $url, $base ) ) {
			return new WP_Error( 'lhc_source', __( 'The source does not belong to the paired Lighthouse instance.', 'lighthouse-connector' ) );
		}
		$limit = (int) wp_max_upload_size();
		if ( $limit && $size > $limit ) {
			return new WP_Error( 'lhc_size', sprintf( __( 'The file is larger than the upload limit of the site (%s).', 'lighthouse-connector' ), size_format( $limit ) ) );
		}

		require_once ABSPATH . 'wp-admin/includes/file.php';
		require_once ABSPATH . 'wp-admin/includes/media.php';
		require_once ABSPATH . 'wp-admin/includes/image.php';

		$tmp = wp_tempnam( $name );
		if ( ! $tmp ) {
			return new WP_Error( 'lhc_tmp', __( 'No temporary file could be created.', 'lighthouse-connector' ) );
		}
		$response = wp_remote_get(
			$url,
			array(
				'timeout'  => 300,
				'stream'   => true,
				'filename' => $tmp,
			)
		);
		if ( is_wp_error( $response ) || 200 !== (int) wp_remote_retrieve_response_code( $response ) ) {
			wp_delete_file( $tmp );
			return new WP_Error( 'lhc_download', __( 'The file could not be loaded from Lighthouse.', 'lighthouse-connector' ) );
		}
		if ( (int) filesize( $tmp ) !== $size || ! hash_equals( $hash, (string) hash_file( 'sha256', $tmp ) ) ) {
			wp_delete_file( $tmp );
			return new WP_Error( 'lhc_signature', __( 'The file did not arrive unchanged. Nothing was saved.', 'lighthouse-connector' ) );
		}

		$title = sanitize_text_field( self::str_arg( $args, 'title' ) );
		$id    = media_handle_sideload(
			array(
				'name'     => $name,
				'tmp_name' => $tmp,
			),
			0,
			null,
			'' !== $title ? array( 'post_title' => $title ) : array()
		);
		if ( is_wp_error( $id ) ) {
			if ( file_exists( $tmp ) ) {
				wp_delete_file( $tmp );
			}
			return new WP_Error( 'lhc_rejected', wp_strip_all_tags( $id->get_error_message() ) );
		}
		$alt = sanitize_text_field( self::str_arg( $args, 'alt' ) );
		if ( '' !== $alt ) {
			update_post_meta( $id, '_wp_attachment_image_alt', $alt );
		}
		return array(
			'message' => __( 'Uploaded.', 'lighthouse-connector' ),
			'id'      => (int) $id,
		);
	}

	/**
	 * Where a media file is used: as featured image, inside the content of pages and posts,
	 * in custom fields (page builders store their layouts there) and in the site settings.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function media_usage( array $args ) {
		global $wpdb;
		$id   = self::int_arg( $args, 'id', 0, 0, PHP_INT_MAX );
		$post = $id ? get_post( $id ) : null;
		if ( ! $post || 'attachment' !== $post->post_type ) {
			return new WP_Error( 'lhc_missing', __( 'The file no longer exists on the site.', 'lighthouse-connector' ) );
		}
		$found = array();
		$add   = function ( $post_id, $how ) use ( &$found, $id ) {
			$post_id = (int) $post_id;
			if ( $post_id === $id ) {
				return;
			}
			if ( ! isset( $found[ $post_id ] ) ) {
				$found[ $post_id ] = array();
			}
			$found[ $post_id ][ $how ] = true;
		};

		// Featured image.
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery, WordPress.DB.DirectDatabaseQuery.NoCaching -- one lookup on request.
		foreach ( $wpdb->get_col( $wpdb->prepare( "SELECT post_id FROM {$wpdb->postmeta} WHERE meta_key = '_thumbnail_id' AND meta_value = %s LIMIT 200", (string) $id ) ) as $post_id ) {
			$add( $post_id, 'featured' );
		}

		// Content: the file by its address in any size, the image class, block attributes and galleries.
		$file = (string) get_post_meta( $id, '_wp_attached_file', true );
		$stem = '' !== $file ? preg_replace( '/(-scaled)?\.[A-Za-z0-9]+$/', '', $file ) : '';
		$like = array( '%wp-image-' . $id . '%', '%"id":' . $id . '%', '%Id":' . $id . '%', '%ID":' . $id . '%' );
		if ( '' !== $stem ) {
			$like[] = '%' . $wpdb->esc_like( $stem ) . '%';
		}
		// The address of the file in any size; JSON of page builders escapes the slashes.
		$by_address = function ( $text ) use ( $stem ) {
			return '' !== $stem && preg_match( '#' . str_replace( '/', '\\\\?/', preg_quote( $stem, '#' ) ) . '(-scaled|-\d+x\d+|-e\d+)*\.[A-Za-z0-9]+#', $text );
		};
		$in_content = function ( $text ) use ( $id, $by_address ) {
			if ( preg_match( '/wp-image-' . $id . '\b/', $text ) ) {
				return true;
			}
			// Attributes of the blocks that show a file, and the usual names for a file in other blocks.
			if ( preg_match( '/<!--\s+wp:(image|cover|file|video|audio|gallery|media-text)\s[^>]*"(id|mediaId)":\s*' . $id . '\b/', $text ) || preg_match( '/"(media|image|img|backgroundImage)(Id|ID)":\s*"?' . $id . '\b/', $text ) ) {
				return true;
			}
			if ( preg_match( '/("ids":\s*\[|\bids=["\'])[\d,\s"]*\b' . $id . '\b/', $text ) ) {
				return true;
			}
			return (bool) $by_address( $text );
		};
		$where      = implode( ' OR ', array_fill( 0, count( $like ), 'post_content LIKE %s' ) );
		$like[]     = '%ids%';
		$like[]     = '%' . $id . '%';
		// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery, WordPress.DB.DirectDatabaseQuery.NoCaching, WordPress.DB.PreparedSQL.InterpolatedNotPrepared, WordPress.DB.PreparedSQLPlaceholders.ReplacementsWrongNumber -- placeholders are built above.
		$rows = $wpdb->get_results( $wpdb->prepare( "SELECT ID, post_content FROM {$wpdb->posts} WHERE post_type NOT IN ('revision','attachment','nav_menu_item','customize_changeset','oembed_cache') AND post_status NOT IN ('auto-draft','inherit') AND ( {$where} OR ( post_content LIKE %s AND post_content LIKE %s ) ) LIMIT 1000", $like ) );
		foreach ( (array) $rows as $row ) {
			if ( $in_content( (string) $row->post_content ) ) {
				$add( $row->ID, 'content' );
			}
		}

		// Custom fields, where page builders keep their layouts.
		if ( '' !== $stem ) {
			// phpcs:ignore WordPress.DB.DirectDatabaseQuery.DirectQuery, WordPress.DB.DirectDatabaseQuery.NoCaching -- one lookup on request.
			$rows = $wpdb->get_results( $wpdb->prepare( "SELECT post_id, meta_value FROM {$wpdb->postmeta} WHERE meta_key NOT IN ('_wp_attached_file','_wp_attachment_metadata','_wp_attachment_backup_sizes') AND ( meta_value LIKE %s OR meta_value LIKE %s ) LIMIT 300", '%' . $wpdb->esc_like( $stem ) . '%', '%' . $wpdb->esc_like( str_replace( '/', '\\/', $stem ) ) . '%' ) );
			foreach ( (array) $rows as $row ) {
				if ( $by_address( (string) $row->meta_value ) ) {
					$add( $row->post_id, 'field' );
				}
			}
		}

		$labels = array(
			'featured' => __( 'Featured image', 'lighthouse-connector' ),
			'content'  => __( 'In the content', 'lighthouse-connector' ),
			'field'    => __( 'In a field', 'lighthouse-connector' ),
		);
		$usages = array();
		foreach ( $found as $post_id => $how ) {
			$used = get_post( $post_id );
			if ( ! $used || in_array( $used->post_type, array( 'revision', 'attachment' ), true ) ) {
				continue;
			}
			$type     = get_post_type_object( $used->post_type );
			$usages[] = array(
				'id'      => (int) $post_id,
				'title'   => '' !== $used->post_title ? $used->post_title : '#' . $post_id,
				'type'    => $used->post_type,
				'kind'    => $type ? $type->labels->singular_name : $used->post_type,
				'status'  => $used->post_status,
				'link'    => (string) get_permalink( $used ),
				'managed' => '' !== self::base_of( $used->post_type ),
				'how'     => implode( ', ', array_values( array_intersect_key( $labels, $how ) ) ),
			);
			if ( count( $usages ) >= 200 ) {
				break;
			}
		}
		usort(
			$usages,
			function ( $a, $b ) {
				return strcasecmp( $a['title'], $b['title'] );
			}
		);
		$settings = array();
		if ( (int) get_option( 'site_icon' ) === $id ) {
			$settings[] = __( 'Site icon', 'lighthouse-connector' );
		}
		if ( (int) get_theme_mod( 'custom_logo' ) === $id ) {
			$settings[] = 'Logo';
		}
		$header = get_theme_mod( 'header_image_data' );
		if ( ( is_object( $header ) && isset( $header->attachment_id ) && (int) $header->attachment_id === $id ) || $by_address( (string) get_theme_mod( 'header_image' ) ) ) {
			$settings[] = __( 'Header image', 'lighthouse-connector' );
		}
		if ( $by_address( (string) get_theme_mod( 'background_image' ) ) ) {
			$settings[] = __( 'Background image', 'lighthouse-connector' );
		}
		return array(
			'usages'   => $usages,
			'settings' => $settings,
		);
	}

	/**
	 * Route of an existing media file.
	 *
	 * @param array $args Arguments with id.
	 * @return string|WP_Error
	 */
	private static function media_route( array $args ) {
		$id = self::int_arg( $args, 'id', 0, 0, PHP_INT_MAX );
		if ( ! $id || 'attachment' !== get_post_type( $id ) ) {
			return new WP_Error( 'lhc_missing', __( 'The file no longer exists on the site.', 'lighthouse-connector' ) );
		}
		return '/wp/v2/media/' . $id;
	}

	/**
	 * Changes title, alternative text and caption of a media file.
	 *
	 * @param array $args id, title, alt, caption.
	 * @return array|WP_Error
	 */
	private static function media_update( array $args ) {
		$route = self::media_route( $args );
		if ( is_wp_error( $route ) ) {
			return $route;
		}
		$params = array();
		$map    = array(
			'title'   => 'title',
			'alt'     => 'alt_text',
			'caption' => 'caption',
		);
		foreach ( $map as $key => $field ) {
			if ( isset( $args[ $key ] ) && is_string( $args[ $key ] ) ) {
				$params[ $field ] = $args[ $key ];
			}
		}
		$response = self::rest( 'POST', $route, $params );
		return is_wp_error( $response ) ? $response : array( 'message' => __( 'Saved.', 'lighthouse-connector' ) );
	}

	/**
	 * Deletes a media file including its generated sizes.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function media_delete( array $args ) {
		$route = self::media_route( $args );
		if ( is_wp_error( $route ) ) {
			return $route;
		}
		$response = self::rest( 'DELETE', $route, array( 'force' => true ) );
		return is_wp_error( $response ) ? $response : array( 'message' => __( 'Deleted.', 'lighthouse-connector' ) );
	}

	/* ------------------------------------------------------------------ users */

	/**
	 * Roles of this site with their display names.
	 *
	 * @return array[]
	 */
	private static function roles() {
		$roles = array();
		foreach ( wp_roles()->roles as $key => $role ) {
			$roles[] = array(
				'key'  => (string) $key,
				'name' => translate_user_role( $role['name'] ),
			);
		}
		return $roles;
	}

	/**
	 * Short form of a user.
	 *
	 * @param array $item REST data.
	 * @return array
	 */
	private static function user_row( array $item ) {
		$id = (int) $item['id'];
		return array(
			'id'         => $id,
			'login'      => isset( $item['username'] ) ? (string) $item['username'] : '',
			'name'       => isset( $item['name'] ) ? (string) $item['name'] : '',
			'first_name' => isset( $item['first_name'] ) ? (string) $item['first_name'] : '',
			'last_name'  => isset( $item['last_name'] ) ? (string) $item['last_name'] : '',
			'email'      => isset( $item['email'] ) ? (string) $item['email'] : '',
			'roles'      => isset( $item['roles'] ) && is_array( $item['roles'] ) ? array_values( array_map( 'strval', $item['roles'] ) ) : array(),
			'registered' => isset( $item['registered_date'] ) ? (string) $item['registered_date'] : '',
			'tech'       => LHC_Tech_User::is( $id ),
			'sessions'   => class_exists( 'WP_Session_Tokens' ) ? count( WP_Session_Tokens::get_instance( $id )->get_all() ) : 0,
		);
	}

	/**
	 * Lists users.
	 *
	 * @param array $args search, role, page, per_page.
	 * @return array|WP_Error
	 */
	private static function roles_list( array $args ) {
		return LHC_Roles::describe();
	}

	private static function roles_save( array $args ) {
		return LHC_Roles::save( $args );
	}

	private static function roles_create( array $args ) {
		return LHC_Roles::create( $args );
	}

	private static function roles_delete( array $args ) {
		return LHC_Roles::delete( $args );
	}

	private static function roles_cap_add( array $args ) {
		return LHC_Roles::cap_add( $args );
	}

	private static function roles_cap_remove( array $args ) {
		return LHC_Roles::cap_remove( $args );
	}

	private static function users_list( array $args ) {
		$params = array(
			'context'  => 'edit',
			'per_page' => self::int_arg( $args, 'per_page', 100, 1, 100 ),
			'page'     => self::int_arg( $args, 'page', 1, 1, 100000 ),
			'orderby'  => 'name',
			'order'    => 'asc',
		);
		$search = trim( self::str_arg( $args, 'search' ) );
		if ( '' !== $search ) {
			$params['search'] = $search;
		}
		// One role or several: accounts with any of them.
		$roles = isset( $args['roles'] ) && is_array( $args['roles'] ) ? array_values( array_filter( array_map( 'sanitize_key', array_filter( $args['roles'], 'is_scalar' ) ) ) ) : array();
		$role  = self::str_arg( $args, 'role' );
		if ( '' !== $role ) {
			$roles[] = sanitize_key( $role );
		}
		$roles = array_slice( array_values( array_unique( $roles ) ), 0, 50 );
		if ( $roles ) {
			$params['roles'] = $roles;
		}
		// For the overview of users in Lighthouse only the accounts with the chosen roles.
		$overview = LHC_Admin::overview_roles();
		if ( ! $roles && ! empty( $args['overview'] ) && $overview ) {
			$params['roles'] = $overview;
		}
		// The technical user is managed in the connector only and never part of this list.
		$tech = LHC_Tech_User::ids();
		if ( $tech ) {
			$params['exclude'] = $tech;
		}
		$response = self::rest( 'GET', '/wp/v2/users', $params );
		if ( is_wp_error( $response ) ) {
			return $response;
		}
		return array_merge(
			self::paging( $response ),
			array(
				'items'          => array_map( array( __CLASS__, 'user_row' ), array_values( self::data( $response ) ) ),
				'roles'          => self::roles(),
				'overview_roles' => $overview,
			)
		);
	}

	/**
	 * Checks that a role exists on this site.
	 *
	 * @param string $role Role key.
	 * @return bool
	 */
	private static function role_exists( $role ) {
		return '' !== $role && null !== get_role( $role );
	}

	/**
	 * Loads the user a command refers to. The technical user is never a valid target.
	 *
	 * @param array $args Arguments with id.
	 * @return WP_User|WP_Error
	 */
	private static function target_user( array $args ) {
		$id   = self::int_arg( $args, 'id', 0, 0, PHP_INT_MAX );
		$user = $id ? get_userdata( $id ) : false;
		if ( ! $user ) {
			return new WP_Error( 'lhc_missing', __( 'The user no longer exists on the site.', 'lighthouse-connector' ) );
		}
		if ( LHC_Tech_User::is( $id ) ) {
			return new WP_Error( 'lhc_protected', __( 'The technical user is managed only in the connector.', 'lighthouse-connector' ) );
		}
		return $user;
	}

	/**
	 * Whether a user is the only administrator besides the technical user.
	 *
	 * @param WP_User $user User.
	 * @return bool
	 */
	private static function is_last_admin( $user ) {
		if ( ! in_array( 'administrator', (array) $user->roles, true ) ) {
			return false;
		}
		$others = get_users(
			array(
				'role'    => 'administrator',
				'exclude' => array_filter( array_merge( array( (int) $user->ID ), LHC_Tech_User::ids() ) ),
				'number'  => 1,
				'fields'  => 'ID',
			)
		);
		return empty( $others );
	}

	/**
	 * Creates a user. WordPress sets a random password; the user gets a link to set an own
	 * one only when the command asks for the e-mail.
	 *
	 * @param array $args login, email, role, first_name, last_name, notify.
	 * @return array|WP_Error
	 */
	private static function users_create( array $args ) {
		$role = self::str_arg( $args, 'role' );
		if ( ! self::role_exists( $role ) ) {
			return new WP_Error( 'lhc_args', __( 'The role does not exist on this site.', 'lighthouse-connector' ) );
		}
		$response = self::rest(
			'POST',
			'/wp/v2/users',
			array(
				'username'   => self::str_arg( $args, 'login' ),
				'email'      => self::str_arg( $args, 'email' ),
				'first_name' => self::str_arg( $args, 'first_name' ),
				'last_name'  => self::str_arg( $args, 'last_name' ),
				'password'   => wp_generate_password( 32, true, false ),
				'roles'      => array( $role ),
			)
		);
		if ( is_wp_error( $response ) ) {
			return $response;
		}
		$data   = self::data( $response );
		$id     = isset( $data['id'] ) ? (int) $data['id'] : 0;
		$mailed = false;
		if ( $id && ! empty( $args['notify'] ) ) {
			wp_new_user_notification( $id, null, 'user' );
			$mailed = true;
		}
		return array(
			'message' => $mailed ? __( 'Created. The email with the password link is on its way.', 'lighthouse-connector' ) : __( 'Created.', 'lighthouse-connector' ),
			'id'      => $id,
			'mailed'  => $mailed,
		);
	}

	/**
	 * Changes name, e-mail address and role of a user.
	 *
	 * @param array $args id, email, first_name, last_name, name, role.
	 * @return array|WP_Error
	 */
	private static function users_update( array $args ) {
		$user = self::target_user( $args );
		if ( is_wp_error( $user ) ) {
			return $user;
		}
		$params = array();
		foreach ( array( 'email', 'first_name', 'last_name', 'name' ) as $key ) {
			if ( isset( $args[ $key ] ) && is_string( $args[ $key ] ) ) {
				$params[ $key ] = $args[ $key ];
			}
		}
		$role = self::str_arg( $args, 'role' );
		if ( '' !== $role && ! in_array( $role, (array) $user->roles, true ) ) {
			if ( ! self::role_exists( $role ) ) {
				return new WP_Error( 'lhc_args', __( 'The role does not exist on this site.', 'lighthouse-connector' ) );
			}
			if ( 'administrator' !== $role && self::is_last_admin( $user ) ) {
				return new WP_Error( 'lhc_protected', __( 'This is the last administrator of the site. Their role stays.', 'lighthouse-connector' ) );
			}
			$params['roles'] = array( $role );
		}
		if ( ! $params ) {
			return array( 'message' => __( 'No change.', 'lighthouse-connector' ) );
		}
		$response = self::rest( 'POST', '/wp/v2/users/' . (int) $user->ID, $params );
		return is_wp_error( $response ) ? $response : array( 'message' => __( 'Saved.', 'lighthouse-connector' ) );
	}

	/**
	 * Deletes a user. The content goes to another user or is deleted as well; the
	 * command has to say which.
	 *
	 * @param array $args id, content ("reassign" or "delete"), reassign (user ID).
	 * @return array|WP_Error
	 */
	private static function users_delete( array $args ) {
		$user = self::target_user( $args );
		if ( is_wp_error( $user ) ) {
			return $user;
		}
		if ( self::is_last_admin( $user ) ) {
			return new WP_Error( 'lhc_protected', __( 'This is the last administrator of the site. They are not deleted.', 'lighthouse-connector' ) );
		}
		$mode = self::str_arg( $args, 'content' );
		if ( 'reassign' === $mode ) {
			$reassign = self::int_arg( $args, 'reassign', 0, 0, PHP_INT_MAX );
			if ( ! $reassign || $reassign === (int) $user->ID || ! get_userdata( $reassign ) ) {
				return new WP_Error( 'lhc_args', __( 'The recipient of the content is missing or invalid.', 'lighthouse-connector' ) );
			}
		} elseif ( 'delete' === $mode ) {
			$reassign = 'false';
		} else {
			return new WP_Error( 'lhc_args', __( 'It is not stated what happens to the content.', 'lighthouse-connector' ) );
		}
		$response = self::rest(
			'DELETE',
			'/wp/v2/users/' . (int) $user->ID,
			array(
				'force'    => true,
				'reassign' => $reassign,
			)
		);
		return is_wp_error( $response ) ? $response : array( 'message' => __( 'Deleted.', 'lighthouse-connector' ) );
	}

	/**
	 * Sends the user the regular WordPress e-mail with a link to set a new password.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function users_reset( array $args ) {
		$user = self::target_user( $args );
		if ( is_wp_error( $user ) ) {
			return $user;
		}
		$result = retrieve_password( $user->user_login );
		if ( is_wp_error( $result ) ) {
			return new WP_Error( 'lhc_rejected', wp_strip_all_tags( $result->get_error_message() ) );
		}
		return array( 'message' => __( 'The email with the link is on its way.', 'lighthouse-connector' ) );
	}

	/**
	 * Ends all sessions of a user.
	 *
	 * @param array $args id.
	 * @return array|WP_Error
	 */
	private static function users_logout( array $args ) {
		$user = self::target_user( $args );
		if ( is_wp_error( $user ) ) {
			return $user;
		}
		WP_Session_Tokens::get_instance( (int) $user->ID )->destroy_all();
		return array( 'message' => __( 'All sessions ended.', 'lighthouse-connector' ) );
	}
}
