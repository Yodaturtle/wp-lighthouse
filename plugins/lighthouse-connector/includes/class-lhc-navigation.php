<?php
/**
 * Menus of the site: the classic menus with their theme locations and the navigations of
 * block themes.
 *
 * @package LighthouseConnector
 */

defined( 'ABSPATH' ) || exit;

/**
 * Reads and writes menus as a tree of entries. Both kinds of menus share the same shape:
 *
 *   id        number of a classic menu entry, 0 for a new one
 *   key       mark of a block of a navigation as it was read, empty for a new one
 *   kind      post_type, taxonomy, custom, or block (a block of a navigation that is no link)
 *   object    post type or taxonomy of the linked object
 *   object_id the linked object
 *   title     own label of the entry; empty takes the title of the linked object (classic menus)
 *   label     label as shown
 *   url       address of a custom link
 *   blank     opens in a new window
 *   children  entries below
 *
 * Every write compares the state the menu was read in with the current one first, so a change
 * made meanwhile on the site is not overwritten.
 */
class LHC_Navigation {

	const MAX_ITEMS  = 500;
	const MAX_DEPTH  = 8;
	const MAX_TITLE  = 200;
	const MAX_NAME   = 120;
	const SEARCH_MAX = 20;

	/**
	 * Lists the menus, the navigations and the theme locations.
	 *
	 * @return array
	 */
	public static function listing() {
		$locations = array();
		$assigned  = get_nav_menu_locations();
		foreach ( get_registered_nav_menus() as $slug => $label ) {
			$locations[] = array(
				'slug'  => (string) $slug,
				'label' => wp_strip_all_tags( (string) $label ),
				'menu'  => isset( $assigned[ $slug ] ) ? (int) $assigned[ $slug ] : 0,
			);
		}
		$menus = array();
		foreach ( wp_get_nav_menus() as $menu ) {
			$menus[] = array(
				'kind'      => 'classic',
				'id'        => (int) $menu->term_id,
				'name'      => $menu->name,
				'count'     => (int) $menu->count,
				'locations' => array_values( array_map( 'strval', array_keys( array_filter( $assigned, fn( $id ) => (int) $id === (int) $menu->term_id ) ) ) ),
			);
		}
		$navigations = array();
		if ( post_type_exists( 'wp_navigation' ) ) {
			$posts = get_posts(
				array(
					'post_type'      => 'wp_navigation',
					'post_status'    => array( 'publish', 'draft' ),
					'posts_per_page' => 100,
					'orderby'        => 'title',
					'order'          => 'ASC',
				)
			);
			foreach ( $posts as $post ) {
				$navigations[] = array(
					'kind'     => 'navigation',
					'id'       => (int) $post->ID,
					'name'     => '' !== $post->post_title ? $post->post_title : sprintf( '#%d', $post->ID ),
					'count'    => count( self::top_blocks( $post->post_content ) ),
					'status'   => $post->post_status,
					'modified' => (int) get_post_modified_time( 'U', true, $post ),
				);
			}
		}
		return array(
			'block_theme' => function_exists( 'wp_is_block_theme' ) && wp_is_block_theme(),
			'locations'   => $locations,
			'menus'       => $menus,
			'navigations' => $navigations,
			'objects'     => self::objects(),
		);
	}

	/**
	 * Kinds of content a menu entry can link to.
	 *
	 * @return array
	 */
	private static function objects() {
		$out = array();
		foreach ( get_post_types( array( 'show_in_nav_menus' => true ), 'objects' ) as $type ) {
			$out[] = array(
				'kind'   => 'post_type',
				'object' => $type->name,
				'label'  => $type->labels->name,
				'one'    => $type->labels->singular_name,
			);
		}
		foreach ( get_taxonomies( array( 'show_in_nav_menus' => true ), 'objects' ) as $tax ) {
			$out[] = array(
				'kind'   => 'taxonomy',
				'object' => $tax->name,
				'label'  => $tax->labels->name,
				'one'    => $tax->labels->singular_name,
			);
		}
		return $out;
	}

	/**
	 * Reads one menu or navigation.
	 *
	 * @param array $args kind, id.
	 * @return array|WP_Error
	 */
	public static function get( array $args ) {
		$kind = isset( $args['kind'] ) ? (string) $args['kind'] : '';
		$id   = isset( $args['id'] ) ? (int) $args['id'] : 0;
		if ( 'classic' === $kind ) {
			$menu = wp_get_nav_menu_object( $id );
			if ( ! $menu ) {
				return self::missing();
			}
			$items = self::classic_tree( $id );
			$state = self::classic_state( $menu, $id );
			return array(
				'kind'      => 'classic',
				'id'        => $id,
				'name'      => $menu->name,
				'items'     => $items,
				'hash'      => hash( 'sha256', wp_json_encode( $state ) ),
				'locations' => array_values( array_map( 'strval', array_keys( array_filter( get_nav_menu_locations(), fn( $m ) => (int) $m === $id ) ) ) ),
			);
		}
		if ( 'navigation' === $kind ) {
			$post = self::navigation_post( $id );
			if ( ! $post ) {
				return self::missing();
			}
			$keys = array();
			return array(
				'kind'  => 'navigation',
				'id'    => $id,
				'name'  => $post->post_title,
				'items' => self::block_items( parse_blocks( $post->post_content ), $keys ),
				'hash'  => self::navigation_hash( $post ),
			);
		}
		return new WP_Error( 'lhc_invalid', __( 'Unknown kind of menu.', 'lighthouse-connector' ) );
	}

	/**
	 * Creates or changes a menu or navigation.
	 *
	 * @param array $args kind, id (0 for a new one), name, items, hash (of the state it was read in).
	 * @return array|WP_Error The menu as it is afterwards.
	 */
	public static function save( array $args ) {
		$kind  = isset( $args['kind'] ) ? (string) $args['kind'] : '';
		$id    = isset( $args['id'] ) ? (int) $args['id'] : 0;
		$name  = isset( $args['name'] ) ? trim( sanitize_text_field( (string) $args['name'] ) ) : '';
		$items = isset( $args['items'] ) && is_array( $args['items'] ) ? $args['items'] : array();
		if ( '' === $name || strlen( $name ) > self::MAX_NAME ) {
			return new WP_Error( 'lhc_invalid', __( 'The menu needs a name of at most 120 characters.', 'lighthouse-connector' ) );
		}
		$count = 0;
		$tree  = self::clean_items( $items, 1, $count, 'navigation' === $kind );
		if ( is_wp_error( $tree ) ) {
			return $tree;
		}
		if ( 'classic' === $kind ) {
			$result = self::save_classic( $id, $name, $tree, isset( $args['hash'] ) ? (string) $args['hash'] : '' );
		} elseif ( 'navigation' === $kind && post_type_exists( 'wp_navigation' ) ) {
			$result = self::save_navigation( $id, $name, $tree, isset( $args['hash'] ) ? (string) $args['hash'] : '' );
		} else {
			return new WP_Error( 'lhc_invalid', __( 'Unknown kind of menu.', 'lighthouse-connector' ) );
		}
		if ( is_wp_error( $result ) ) {
			return $result;
		}
		$saved = self::get(
			array(
				'kind' => $kind,
				'id'   => $result,
			)
		);
		if ( ! is_wp_error( $saved ) ) {
			$saved['message'] = $id ? __( 'Menu saved.', 'lighthouse-connector' ) : __( 'Menu created.', 'lighthouse-connector' );
		}
		return $saved;
	}

	/**
	 * Deletes a classic menu, or moves a navigation to the trash.
	 *
	 * @param array $args kind, id.
	 * @return array|WP_Error
	 */
	public static function delete( array $args ) {
		$kind = isset( $args['kind'] ) ? (string) $args['kind'] : '';
		$id   = isset( $args['id'] ) ? (int) $args['id'] : 0;
		if ( 'classic' === $kind ) {
			if ( ! wp_get_nav_menu_object( $id ) ) {
				return self::missing();
			}
			$done = wp_delete_nav_menu( $id );
			if ( ! $done || is_wp_error( $done ) ) {
				return new WP_Error( 'lhc_failed', __( 'The menu could not be deleted.', 'lighthouse-connector' ) );
			}
			return array( 'message' => __( 'Menu deleted.', 'lighthouse-connector' ) );
		}
		if ( 'navigation' === $kind ) {
			if ( ! self::navigation_post( $id ) ) {
				return self::missing();
			}
			if ( ! wp_trash_post( $id ) ) {
				return new WP_Error( 'lhc_failed', __( 'The menu could not be deleted.', 'lighthouse-connector' ) );
			}
			return array( 'message' => __( 'Navigation moved to the trash.', 'lighthouse-connector' ) );
		}
		return new WP_Error( 'lhc_invalid', __( 'Unknown kind of menu.', 'lighthouse-connector' ) );
	}

	/**
	 * Assigns classic menus to the locations of the theme.
	 *
	 * @param array $args locations: slug => menu id (0 for none). Locations not named stay as they are.
	 * @return array|WP_Error
	 */
	public static function locations( array $args ) {
		$wanted = isset( $args['locations'] ) && is_array( $args['locations'] ) ? $args['locations'] : array();
		$known  = get_registered_nav_menus();
		$set    = get_nav_menu_locations();
		foreach ( $wanted as $slug => $menu ) {
			$slug = (string) $slug;
			$menu = (int) $menu;
			if ( ! isset( $known[ $slug ] ) ) {
				return new WP_Error( 'lhc_invalid', __( 'The theme has no such menu location.', 'lighthouse-connector' ) );
			}
			if ( $menu && ! wp_get_nav_menu_object( $menu ) ) {
				return self::missing();
			}
			if ( $menu ) {
				$set[ $slug ] = $menu;
			} else {
				unset( $set[ $slug ] );
			}
		}
		set_theme_mod( 'nav_menu_locations', $set );
		return array(
			'message'   => __( 'Menu locations saved.', 'lighthouse-connector' ),
			'locations' => self::listing()['locations'],
		);
	}

	/**
	 * Finds content a menu entry can link to.
	 *
	 * @param array $args kind (post_type or taxonomy), object, query.
	 * @return array|WP_Error
	 */
	public static function search( array $args ) {
		$kind   = isset( $args['kind'] ) ? (string) $args['kind'] : '';
		$object = isset( $args['object'] ) ? sanitize_key( (string) $args['object'] ) : '';
		$query  = isset( $args['query'] ) ? sanitize_text_field( (string) $args['query'] ) : '';
		$out    = array();
		if ( 'post_type' === $kind && self::linkable_type( $object ) ) {
			$posts = get_posts(
				array(
					'post_type'      => $object,
					'post_status'    => 'publish',
					's'              => $query,
					'posts_per_page' => self::SEARCH_MAX,
					'orderby'        => '' === $query ? 'title' : 'relevance',
					'order'          => 'ASC',
				)
			);
			foreach ( $posts as $post ) {
				$out[] = array(
					'id'    => (int) $post->ID,
					'title' => '' !== $post->post_title ? wp_strip_all_tags( $post->post_title ) : sprintf( '#%d', $post->ID ),
					'url'   => (string) get_permalink( $post ),
				);
			}
		} elseif ( 'taxonomy' === $kind && self::linkable_taxonomy( $object ) ) {
			$terms = get_terms(
				array(
					'taxonomy'   => $object,
					'hide_empty' => false,
					'search'     => $query,
					'number'     => self::SEARCH_MAX,
				)
			);
			foreach ( is_wp_error( $terms ) ? array() : $terms as $term ) {
				$link  = get_term_link( $term );
				$out[] = array(
					'id'    => (int) $term->term_id,
					'title' => wp_strip_all_tags( $term->name ),
					'url'   => is_wp_error( $link ) ? '' : (string) $link,
				);
			}
		} else {
			return new WP_Error( 'lhc_invalid', __( 'Menus cannot link to this kind of content.', 'lighthouse-connector' ) );
		}
		return array( 'results' => $out );
	}

	// ---- shared --------------------------------------------------------------------

	/**
	 * The error for a menu that is gone.
	 *
	 * @return WP_Error
	 */
	private static function missing() {
		return new WP_Error( 'lhc_missing', __( 'The menu no longer exists on the site.', 'lighthouse-connector' ) );
	}

	/**
	 * The error for a menu changed since it was read.
	 *
	 * @return WP_Error
	 */
	private static function changed() {
		return new WP_Error( 'lhc_changed', __( 'The menu was changed on the site in the meantime. Please reload it.', 'lighthouse-connector' ) );
	}

	/**
	 * Whether menus may link to a post type.
	 *
	 * @param string $type Post type.
	 * @return bool
	 */
	private static function linkable_type( $type ) {
		$object = get_post_type_object( $type );
		return $object && ! empty( $object->show_in_nav_menus );
	}

	/**
	 * Whether menus may link to a taxonomy.
	 *
	 * @param string $taxonomy Taxonomy.
	 * @return bool
	 */
	private static function linkable_taxonomy( $taxonomy ) {
		$object = get_taxonomy( $taxonomy );
		return $object && ! empty( $object->show_in_nav_menus );
	}

	/**
	 * Checks the entries sent and brings them into a known shape.
	 *
	 * @param array $items      Entries.
	 * @param int   $depth      Depth of these entries.
	 * @param int   $count      Entries so far.
	 * @param bool  $navigation Whether the entries belong to a navigation, where blocks may stand.
	 * @return array|WP_Error
	 */
	private static function clean_items( array $items, $depth, &$count, $navigation ) {
		if ( $depth > self::MAX_DEPTH ) {
			return new WP_Error( 'lhc_invalid', __( 'Menus have at most eight levels.', 'lighthouse-connector' ) );
		}
		$out = array();
		foreach ( $items as $item ) {
			if ( ! is_array( $item ) ) {
				return new WP_Error( 'lhc_invalid', __( 'A menu entry is not readable.', 'lighthouse-connector' ) );
			}
			if ( ++$count > self::MAX_ITEMS ) {
				return new WP_Error( 'lhc_invalid', __( 'A menu has at most 500 entries.', 'lighthouse-connector' ) );
			}
			$kind  = isset( $item['kind'] ) ? (string) $item['kind'] : '';
			$entry = array(
				'id'        => isset( $item['id'] ) ? max( 0, (int) $item['id'] ) : 0,
				'key'       => isset( $item['key'] ) && is_string( $item['key'] ) ? preg_replace( '/[^a-f0-9-]/', '', $item['key'] ) : '',
				'kind'      => $kind,
				'object'    => isset( $item['object'] ) ? sanitize_key( (string) $item['object'] ) : '',
				'object_id' => isset( $item['object_id'] ) ? max( 0, (int) $item['object_id'] ) : 0,
				'title'     => isset( $item['title'] ) ? trim( sanitize_text_field( (string) $item['title'] ) ) : '',
				'url'       => '',
				'blank'     => ! empty( $item['blank'] ),
			);
			if ( strlen( $entry['title'] ) > self::MAX_TITLE ) {
				return new WP_Error( 'lhc_invalid', __( 'A label has at most 200 characters.', 'lighthouse-connector' ) );
			}
			if ( 'custom' === $kind ) {
				$raw          = isset( $item['url'] ) ? trim( (string) $item['url'] ) : '';
				$entry['url'] = esc_url_raw( $raw, array( 'http', 'https', 'mailto', 'tel' ) );
				// An empty address gives an entry that cannot be clicked.
				if ( '' !== $raw && '' === $entry['url'] && '#' !== $raw ) {
					return new WP_Error( 'lhc_invalid', __( 'A custom link needs an address starting with http, https, mailto or tel, a path or #.', 'lighthouse-connector' ) );
				}
				if ( '#' === $raw ) {
					$entry['url'] = '#';
				}
				if ( '' === $entry['title'] ) {
					return new WP_Error( 'lhc_invalid', __( 'A custom link needs a label.', 'lighthouse-connector' ) );
				}
			} elseif ( 'post_type' === $kind ) {
				$post = get_post( $entry['object_id'] );
				if ( ! $post || $post->post_type !== $entry['object'] || ! self::linkable_type( $entry['object'] ) || 'trash' === $post->post_status ) {
					return new WP_Error( 'lhc_invalid', __( 'A menu entry links to content that does not exist.', 'lighthouse-connector' ) );
				}
			} elseif ( 'taxonomy' === $kind ) {
				$term = get_term( $entry['object_id'], $entry['object'] );
				if ( ! $term || is_wp_error( $term ) || ! self::linkable_taxonomy( $entry['object'] ) ) {
					return new WP_Error( 'lhc_invalid', __( 'A menu entry links to content that does not exist.', 'lighthouse-connector' ) );
				}
			} elseif ( ! ( 'block' === $kind && $navigation && '' !== $entry['key'] ) ) {
				return new WP_Error( 'lhc_invalid', __( 'A menu entry has an unknown kind.', 'lighthouse-connector' ) );
			}
			$children = isset( $item['children'] ) && is_array( $item['children'] ) ? $item['children'] : array();
			if ( 'block' === $kind && $children ) {
				return new WP_Error( 'lhc_invalid', __( 'Only links can carry entries below them.', 'lighthouse-connector' ) );
			}
			$entry['children'] = self::clean_items( $children, $depth + 1, $count, $navigation );
			if ( is_wp_error( $entry['children'] ) ) {
				return $entry['children'];
			}
			$out[] = $entry;
		}
		return $out;
	}

	// ---- classic menus -------------------------------------------------------------

	/**
	 * The entries of a classic menu as a tree.
	 *
	 * @param int $menu_id Menu.
	 * @return array
	 */
	private static function classic_tree( $menu_id ) {
		$items = wp_get_nav_menu_items( $menu_id, array( 'update_post_term_cache' => false ) );
		$nodes = array();
		$order = array();
		foreach ( is_array( $items ) ? $items : array() as $item ) {
			$kind                     = in_array( $item->type, array( 'post_type', 'taxonomy', 'custom' ), true ) ? $item->type : 'custom';
			$nodes[ (int) $item->ID ] = array(
				'id'        => (int) $item->ID,
				'kind'      => $kind,
				'object'    => (string) $item->object,
				'object_id' => 'custom' === $kind ? 0 : (int) $item->object_id,
				'title'     => wp_strip_all_tags( (string) $item->post_title ),
				'label'     => wp_strip_all_tags( (string) $item->title ),
				'url'       => 'custom' === $kind ? (string) $item->url : '',
				'link'      => (string) $item->url,
				'blank'     => '_blank' === $item->target,
				'missing'   => ! empty( $item->_invalid ),
				'parent'    => (int) $item->menu_item_parent,
				'children'  => array(),
			);
			$order[]                  = (int) $item->ID;
		}
		// Children are attached from the deepest entry up, so each subtree is complete when it moves.
		$roots = array();
		foreach ( array_reverse( $order ) as $id ) {
			$parent = $nodes[ $id ]['parent'];
			if ( $parent && isset( $nodes[ $parent ] ) && $parent !== $id ) {
				array_unshift( $nodes[ $parent ]['children'], $nodes[ $id ] );
				unset( $nodes[ $id ] );
			}
		}
		foreach ( $order as $id ) {
			if ( isset( $nodes[ $id ] ) ) {
				$roots[] = $nodes[ $id ];
			}
		}
		return self::strip_parents( $roots );
	}

	/**
	 * Removes the parent numbers used to build the tree.
	 *
	 * @param array $nodes Entries.
	 * @return array
	 */
	private static function strip_parents( array $nodes ) {
		foreach ( $nodes as $i => $node ) {
			unset( $nodes[ $i ]['parent'] );
			$nodes[ $i ]['children'] = self::strip_parents( $node['children'] );
		}
		return $nodes;
	}

	/**
	 * What a change of a classic menu meanwhile is measured against.
	 *
	 * @param WP_Term $menu    Menu.
	 * @param int     $menu_id Menu.
	 * @return array
	 */
	private static function classic_state( $menu, $menu_id ) {
		$state = array( 'name' => $menu->name );
		$items = wp_get_nav_menu_items( $menu_id, array( 'update_post_term_cache' => false ) );
		foreach ( is_array( $items ) ? $items : array() as $item ) {
			$state[] = array( (int) $item->ID, (int) $item->menu_item_parent, (int) $item->menu_order, $item->post_title, $item->type, $item->object, (int) $item->object_id, $item->url, $item->target );
		}
		return $state;
	}

	/**
	 * Writes a classic menu.
	 *
	 * @param int    $id   Menu, 0 for a new one.
	 * @param string $name Name.
	 * @param array  $tree Checked entries.
	 * @param string $hash State the menu was read in.
	 * @return int|WP_Error The menu.
	 */
	private static function save_classic( $id, $name, array $tree, $hash ) {
		$existing = array();
		if ( $id ) {
			$menu = wp_get_nav_menu_object( $id );
			if ( ! $menu ) {
				return self::missing();
			}
			if ( ! hash_equals( hash( 'sha256', wp_json_encode( self::classic_state( $menu, $id ) ) ), $hash ) ) {
				return self::changed();
			}
			foreach ( (array) wp_get_nav_menu_items( $id, array( 'update_post_term_cache' => false ) ) as $item ) {
				$existing[ (int) $item->ID ] = $item;
			}
			if ( $menu->name !== $name ) {
				$renamed = wp_update_nav_menu_object( $id, array( 'menu-name' => $name ) );
				if ( is_wp_error( $renamed ) ) {
					return $renamed;
				}
			}
		} else {
			if ( wp_get_nav_menu_object( $name ) ) {
				return new WP_Error( 'lhc_invalid', __( 'A menu with this name already exists.', 'lighthouse-connector' ) );
			}
			$id = wp_create_nav_menu( $name );
			if ( is_wp_error( $id ) ) {
				return $id;
			}
		}
		// Every entry that is sent with a number must still be part of this menu.
		$check = function ( array $nodes ) use ( &$check, $existing ) {
			foreach ( $nodes as $node ) {
				if ( $node['id'] && ! isset( $existing[ $node['id'] ] ) ) {
					return false;
				}
				if ( ! $check( $node['children'] ) ) {
					return false;
				}
			}
			return true;
		};
		if ( ! $check( $tree ) ) {
			return self::changed();
		}
		$kept     = array();
		$position = 0;
		$write    = function ( array $nodes, $parent ) use ( &$write, &$kept, &$position, $existing, $id ) {
			foreach ( $nodes as $node ) {
				$old   = $node['id'] ? $existing[ $node['id'] ] : null;
				$data  = array(
					'menu-item-object-id'   => 'custom' === $node['kind'] ? 0 : $node['object_id'],
					'menu-item-object'      => 'custom' === $node['kind'] ? 'custom' : $node['object'],
					'menu-item-type'        => $node['kind'],
					'menu-item-title'       => $node['title'],
					'menu-item-url'         => 'custom' === $node['kind'] ? $node['url'] : '',
					'menu-item-target'      => $node['blank'] ? '_blank' : '',
					'menu-item-parent-id'   => $parent,
					'menu-item-position'    => ++$position,
					'menu-item-status'      => 'publish',
					// What Lighthouse does not edit stays as it was.
					'menu-item-description' => $old ? $old->description : '',
					'menu-item-attr-title'  => $old ? $old->attr_title : '',
					'menu-item-classes'     => $old ? implode( ' ', array_filter( (array) $old->classes ) ) : '',
					'menu-item-xfn'         => $old ? $old->xfn : '',
				);
				$saved = wp_update_nav_menu_item( $id, $node['id'], wp_slash( $data ) );
				if ( is_wp_error( $saved ) ) {
					return $saved;
				}
				$kept[ (int) $saved ] = true;
				$inner                = $write( $node['children'], (int) $saved );
				if ( is_wp_error( $inner ) ) {
					return $inner;
				}
			}
			return true;
		};
		$done     = $write( $tree, 0 );
		if ( is_wp_error( $done ) ) {
			return $done;
		}
		foreach ( array_keys( $existing ) as $old_id ) {
			if ( ! isset( $kept[ $old_id ] ) ) {
				wp_delete_post( $old_id, true );
			}
		}
		return (int) $id;
	}

	// ---- navigations of block themes -----------------------------------------------

	/**
	 * A navigation that is not in the trash.
	 *
	 * @param int $id Post.
	 * @return WP_Post|null
	 */
	private static function navigation_post( $id ) {
		$post = $id ? get_post( $id ) : null;
		return $post && 'wp_navigation' === $post->post_type && 'trash' !== $post->post_status ? $post : null;
	}

	/**
	 * What a change of a navigation meanwhile is measured against.
	 *
	 * @param WP_Post $post Navigation.
	 * @return string
	 */
	private static function navigation_hash( $post ) {
		return hash( 'sha256', $post->post_title . "\0" . $post->post_content );
	}

	/**
	 * The blocks of a navigation without the empty ones between them.
	 *
	 * @param string $content Content.
	 * @return array
	 */
	private static function top_blocks( $content ) {
		return array_values( array_filter( parse_blocks( $content ), fn( $b ) => ! empty( $b['blockName'] ) ) );
	}

	/**
	 * Marks a block by its content and the place among blocks with the same content.
	 *
	 * @param array $block Block.
	 * @param array $keys  Marks given so far.
	 * @return string
	 */
	private static function block_key( array $block, array &$keys ) {
		$own = $block;
		unset( $own['innerBlocks'], $own['innerHTML'], $own['innerContent'] );
		$base          = substr( hash( 'sha256', wp_json_encode( $own ) ), 0, 20 );
		$keys[ $base ] = isset( $keys[ $base ] ) ? $keys[ $base ] + 1 : 0;
		return $base . '-' . $keys[ $base ];
	}

	/**
	 * The blocks of a navigation as entries.
	 *
	 * @param array $blocks Blocks.
	 * @param array $keys   Marks given so far.
	 * @return array
	 */
	private static function block_items( array $blocks, array &$keys ) {
		$out = array();
		foreach ( $blocks as $block ) {
			if ( empty( $block['blockName'] ) ) {
				continue;
			}
			$key   = self::block_key( $block, $keys );
			$attrs = isset( $block['attrs'] ) && is_array( $block['attrs'] ) ? $block['attrs'] : array();
			$label = isset( $attrs['label'] ) ? trim( wp_strip_all_tags( html_entity_decode( (string) $attrs['label'], ENT_QUOTES ) ) ) : '';
			if ( in_array( $block['blockName'], array( 'core/navigation-link', 'core/navigation-submenu' ), true ) ) {
				$kind   = isset( $attrs['kind'] ) ? (string) $attrs['kind'] : 'custom';
				$type   = isset( $attrs['type'] ) ? (string) $attrs['type'] : '';
				$object = 'tag' === $type ? 'post_tag' : $type;
				$linked = isset( $attrs['id'] ) ? (int) $attrs['id'] : 0;
				$entry  = array(
					'id'        => 0,
					'key'       => $key,
					'kind'      => 'post-type' === $kind && $linked ? 'post_type' : ( 'taxonomy' === $kind && $linked ? 'taxonomy' : 'custom' ),
					'object'    => $object,
					'object_id' => $linked,
					'title'     => $label,
					'label'     => $label,
					'url'       => isset( $attrs['url'] ) ? (string) $attrs['url'] : '',
					'link'      => isset( $attrs['url'] ) ? (string) $attrs['url'] : '',
					'blank'     => ! empty( $attrs['opensInNewTab'] ),
					'children'  => self::block_items( isset( $block['innerBlocks'] ) ? $block['innerBlocks'] : array(), $keys ),
				);
				if ( 'custom' === $entry['kind'] ) {
					$entry['object']    = '';
					$entry['object_id'] = 0;
				}
				$out[] = $entry;
				continue;
			}
			// Anything else (list of pages, home link, search, social icons ...) stays as it is and can be moved.
			$out[] = array(
				'id'       => 0,
				'key'      => $key,
				'kind'     => 'block',
				'block'    => (string) $block['blockName'],
				'title'    => $label,
				'label'    => '' !== $label ? $label : (string) $block['blockName'],
				'children' => array(),
			);
			// Blocks below such a block travel with it; they get their marks in the same order as when saving.
			self::block_items( isset( $block['innerBlocks'] ) ? $block['innerBlocks'] : array(), $keys );
		}
		return $out;
	}

	/**
	 * The blocks of a navigation by their marks.
	 *
	 * @param array $blocks Blocks.
	 * @param array $keys   Marks given so far.
	 * @param array $found  Blocks by mark.
	 */
	private static function index_blocks( array $blocks, array &$keys, array &$found ) {
		foreach ( $blocks as $block ) {
			if ( empty( $block['blockName'] ) ) {
				continue;
			}
			$found[ self::block_key( $block, $keys ) ] = $block;
			self::index_blocks( isset( $block['innerBlocks'] ) ? $block['innerBlocks'] : array(), $keys, $found );
		}
	}

	/**
	 * Builds the blocks of a navigation from entries.
	 *
	 * @param array $nodes Checked entries.
	 * @param array $found Blocks of the navigation by their marks.
	 * @return array|WP_Error
	 */
	private static function build_blocks( array $nodes, array $found ) {
		$out = array();
		foreach ( $nodes as $node ) {
			$old = '' !== $node['key'] && isset( $found[ $node['key'] ] ) ? $found[ $node['key'] ] : null;
			if ( '' !== $node['key'] && ! $old ) {
				return self::changed();
			}
			if ( 'block' === $node['kind'] ) {
				$out[] = $old;
				continue;
			}
			$attrs = $old && in_array( $old['blockName'], array( 'core/navigation-link', 'core/navigation-submenu' ), true ) && is_array( $old['attrs'] ) ? $old['attrs'] : array();
			// A label that reads the same keeps its formatting.
			$before = isset( $attrs['label'] ) ? trim( wp_strip_all_tags( html_entity_decode( (string) $attrs['label'], ENT_QUOTES ) ) ) : null;
			if ( $before !== $node['title'] ) {
				$attrs['label'] = esc_html( $node['title'] );
			}
			if ( 'custom' === $node['kind'] ) {
				$attrs['kind'] = 'custom';
				$attrs['url']  = $node['url'];
				unset( $attrs['id'], $attrs['type'] );
				if ( '' === $node['url'] ) {
					unset( $attrs['url'] );
				}
			} else {
				$attrs['kind'] = 'post_type' === $node['kind'] ? 'post-type' : 'taxonomy';
				$attrs['type'] = 'post_tag' === $node['object'] ? 'tag' : $node['object'];
				$attrs['id']   = $node['object_id'];
				$link          = 'post_type' === $node['kind'] ? get_permalink( $node['object_id'] ) : get_term_link( (int) $node['object_id'], $node['object'] );
				$attrs['url']  = is_wp_error( $link ) || ! $link ? '' : (string) $link;
				if ( '' === $node['title'] ) {
					$attrs['label'] = esc_html( 'post_type' === $node['kind'] ? get_the_title( $node['object_id'] ) : get_term( $node['object_id'], $node['object'] )->name );
				}
			}
			if ( $node['blank'] ) {
				$attrs['opensInNewTab'] = true;
			} else {
				unset( $attrs['opensInNewTab'] );
			}
			$children = self::build_blocks( $node['children'], $found );
			if ( is_wp_error( $children ) ) {
				return $children;
			}
			$name  = $children ? 'core/navigation-submenu' : 'core/navigation-link';
			$out[] = array(
				'blockName'    => $name,
				'attrs'        => $attrs,
				'innerBlocks'  => $children,
				'innerHTML'    => '',
				'innerContent' => array_fill( 0, count( $children ), null ),
			);
		}
		return $out;
	}

	/**
	 * Writes a navigation.
	 *
	 * @param int    $id   Navigation, 0 for a new one.
	 * @param string $name Name.
	 * @param array  $tree Checked entries.
	 * @param string $hash State the navigation was read in.
	 * @return int|WP_Error The navigation.
	 */
	private static function save_navigation( $id, $name, array $tree, $hash ) {
		$found = array();
		if ( $id ) {
			$post = self::navigation_post( $id );
			if ( ! $post ) {
				return self::missing();
			}
			if ( ! hash_equals( self::navigation_hash( $post ), $hash ) ) {
				return self::changed();
			}
			$keys = array();
			self::index_blocks( parse_blocks( $post->post_content ), $keys, $found );
		}
		$blocks = self::build_blocks( $tree, $found );
		if ( is_wp_error( $blocks ) ) {
			return $blocks;
		}
		$data = array(
			'post_title'   => $name,
			'post_content' => serialize_blocks( $blocks ),
		);
		if ( $id ) {
			$data['ID'] = $id;
			$saved      = wp_update_post( wp_slash( $data ), true );
		} else {
			$data['post_type']   = 'wp_navigation';
			$data['post_status'] = 'publish';
			$saved               = wp_insert_post( wp_slash( $data ), true );
		}
		return is_wp_error( $saved ) ? $saved : (int) $saved;
	}
}
