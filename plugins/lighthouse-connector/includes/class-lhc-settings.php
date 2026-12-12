<?php
/**
 * Remote settings of plugins that opted in (settings interface).
 *
 * @package LighthouseConnector
 */

if ( ! defined( 'ABSPATH' ) ) {
	exit;
}

// Version of the settings interface this connector speaks, for plugins that need it outside the filter.
if ( ! defined( 'LIGHTHOUSE_CONNECTOR_SETTINGS_API' ) ) {
	define( 'LIGHTHOUSE_CONNECTOR_SETTINGS_API', '2.5' );
}

/**
 * Plugins describe their settings to the connector through the filter
 * "lighthouse_connector_settings"; Lighthouse shows them per site. The interface has its own
 * version (see VERSION), independent of the versions of the connector and of Lighthouse.
 *
 * Rules the interface keeps:
 * - It has no address of its own. Descriptions are read and values are written only while the
 *   connector runs a verified, signed command of the coupled Lighthouse instance, and only if the
 *   site has enabled the capability for plugin settings. No request of a visitor or a
 *   signed-in WordPress user reaches the callbacks of a provider.
 * - Values of secret fields never leave the site; they can only be replaced.
 * - A provider receives validated values of declared fields only and may still reject them.
 */
class LHC_Settings {

	/**
	 * Version of the settings interface. The first number changes when existing providers
	 * would have to be adapted, the second when something is added.
	 */
	const VERSION = '2.5';

	const TYPES = array( 'text', 'textarea', 'code', 'number', 'bool', 'select', 'radio', 'multiselect', 'checkboxes', 'secret', 'email', 'url', 'color', 'date', 'time', 'list', 'info', 'rows', 'action' );

	// Types a column of a "rows" field may have.
	const COLUMN_TYPES = array( 'text', 'number', 'bool', 'select', 'email', 'url' );

	// Choice types whose values come from options.
	const CHOICE_TYPES = array( 'select', 'radio', 'multiselect', 'checkboxes' );

	const MAX_ROWS    = 200;
	const MAX_OPTIONS = 500;

	const MAX_PROVIDERS = 60;
	const MAX_FIELDS    = 250;
	const MAX_TEXT      = 20000;
	const MAX_LIST      = 200;

	// Files an action takes or hands out (interface 2.5): data formats only, up to this size.
	const MAX_FILE        = 2097152;
	const FILE_EXTENSIONS = array( 'json', 'xml', 'csv', 'txt', 'yml', 'yaml', 'ini', 'zip' );

	/**
	 * True only while a verified command of Lighthouse is being carried out.
	 *
	 * @var bool
	 */
	private static $open = false;

	/**
	 * Version of the interface for the command being carried out: the lower one of this
	 * connector and of the Lighthouse that asks. Without a statement of Lighthouse it is 2.1.
	 *
	 * @var string
	 */
	private static $api = '2.1';

	/**
	 * Sets the version of the interface for a command from what Lighthouse states.
	 *
	 * @param array $args Command arguments.
	 */
	private static function negotiate( array $args ) {
		$asked     = isset( $args['api'] ) && is_string( $args['api'] ) && preg_match( '/^\d+\.\d+$/', $args['api'] ) ? $args['api'] : '2.1';
		self::$api = version_compare( $asked, self::VERSION, '<' ) ? $asked : self::VERSION;
	}

	/**
	 * Whether the interface of the current command knows what came with a version.
	 *
	 * @param string $version Version.
	 * @return bool
	 */
	private static function speaks( $version ) {
		return version_compare( self::$api, $version, '>=' );
	}

	/**
	 * Runs a callback with the interface open. Called by the command dispatcher only.
	 *
	 * @param callable $callback What to run.
	 * @return mixed
	 */
	public static function during_command( $callback ) {
		self::$open = true;
		try {
			return call_user_func( $callback );
		} finally {
			self::$open = false;
		}
	}

	/**
	 * Plain text of limited length.
	 *
	 * @param mixed $value Raw value.
	 * @param int   $max   Longest result.
	 * @return string
	 */
	private static function text( $value, $max = 300 ) {
		$value = is_scalar( $value ) ? wp_strip_all_tags( (string) $value ) : '';
		return function_exists( 'mb_substr' ) ? mb_substr( $value, 0, $max ) : substr( $value, 0, $max );
	}

	/**
	 * Name, version and state of the plugin a provider belongs to, as WordPress shows it.
	 *
	 * @param string $slug Provider slug.
	 * @param array  $def  Raw provider.
	 * @return array|null
	 */
	private static function plugin_of( $slug, array $def ) {
		if ( ! function_exists( 'get_plugins' ) ) {
			require_once ABSPATH . 'wp-admin/includes/plugin.php';
		}
		$plugins = get_plugins();
		$file    = isset( $def['plugin'] ) && is_string( $def['plugin'] ) ? $def['plugin'] : '';
		if ( '' === $file || ! isset( $plugins[ $file ] ) ) {
			$file = '';
			// Without a declared file the folder or file name has to match the slug.
			foreach ( array_keys( $plugins ) as $candidate ) {
				if ( dirname( $candidate ) === $slug || basename( $candidate, '.php' ) === $slug ) {
					$file = $candidate;
					break;
				}
			}
		}
		if ( '' === $file ) {
			return null;
		}
		return array(
			'file'    => $file,
			'name'    => self::text( $plugins[ $file ]['Name'] ),
			'version' => self::text( $plugins[ $file ]['Version'], 40 ),
			'active'  => is_plugin_active( $file ),
		);
	}

	/**
	 * Normalises a list of choices: "value => label" or a list of entries with "value" and
	 * "label" and, from interface 2.2, hint, tag, tag_style, depth, group, title and state.
	 *
	 * @param mixed $source Raw choices.
	 * @return array
	 */
	private static function choices_of( $source ) {
		$options = array();
		foreach ( (array) $source as $value => $label ) {
			if ( is_array( $label ) && isset( $label['value'] ) && is_scalar( $label['value'] ) ) {
				$entry = array(
					'value' => (string) $label['value'],
					'label' => isset( $label['label'] ) ? self::text( $label['label'] ) : (string) $label['value'],
				);
				foreach ( array( 'hint', 'tag', 'group', 'title' ) as $key ) {
					if ( isset( $label[ $key ] ) && '' !== (string) $label[ $key ] ) {
						$entry[ $key ] = self::text( $label[ $key ], 'title' === $key || 'hint' === $key ? 600 : 80 );
					}
				}
				if ( isset( $label['tag_style'] ) && in_array( $label['tag_style'], array( 'blue', 'purple', 'grey', 'green', 'red' ), true ) ) {
					$entry['tag_style'] = $label['tag_style'];
				}
				if ( isset( $label['depth'] ) && is_numeric( $label['depth'] ) ) {
					$entry['depth'] = max( 0, min( 12, (int) $label['depth'] ) );
				}
				if ( isset( $label['state'] ) && in_array( $label['state'], array( 'ok', 'name_only', 'orphaned' ), true ) ) {
					$entry['state'] = $label['state'];
				}
				$options[] = $entry;
			} elseif ( ! is_array( $label ) ) {
				$options[] = array(
					'value' => (string) $value,
					'label' => self::text( $label ),
				);
			}
			if ( count( $options ) >= self::MAX_OPTIONS ) {
				break;
			}
		}
		return $options;
	}

	/**
	 * Normalises the options of a choice field. Options loaded on demand are called with the
	 * search text.
	 *
	 * @param array       $field Raw field.
	 * @param string|null $query Search text for options loaded on demand; null for the others.
	 * @return array
	 */
	private static function options_of( array $field, $query = null ) {
		if ( ! isset( $field['options'] ) ) {
			return array();
		}
		if ( ! is_callable( $field['options'] ) ) {
			$source = $field['options'];
		} else {
			$source = null === $query ? call_user_func( $field['options'] ) : call_user_func( $field['options'], (string) $query );
		}
		return self::choices_of( $source );
	}

	/**
	 * Normalises one field definition, or one column of a "rows" field.
	 *
	 * @param array $field  Raw field.
	 * @param bool  $column Whether it is a column of a "rows" field.
	 * @return array|null
	 */
	private static function field_of( $field, $column = false ) {
		if ( ! is_array( $field ) || empty( $field['key'] ) || ! is_string( $field['key'] ) || ! preg_match( '/^[A-Za-z0-9_.\-]{1,80}$/', $field['key'] ) ) {
			return null;
		}
		$types = $column ? self::COLUMN_TYPES : self::TYPES;
		$type  = isset( $field['type'] ) && in_array( $field['type'], $types, true ) ? $field['type'] : 'text';
		// A list of rows needs a Lighthouse that shows it; for an older one the field stays away
		// rather than being shown as text and losing its values.
		if ( 'rows' === $type && ! self::speaks( '2.2' ) ) {
			return null;
		}
		// A button that runs a callback of the provider without saving (interface 2.3).
		if ( 'action' === $type && ( ! self::speaks( '2.3' ) || ! isset( $field['run'] ) || ! is_callable( $field['run'] ) ) ) {
			return null;
		}
		// An action that takes or hands out a file needs a Lighthouse that exchanges files (interface 2.5).
		if ( 'action' === $type && ( isset( $field['upload'] ) || ! empty( $field['download'] ) ) && ! self::speaks( '2.5' ) ) {
			return null;
		}
		$out = array(
			'key'   => $field['key'],
			'label' => isset( $field['label'] ) ? self::text( $field['label'] ) : $field['key'],
			'type'  => $type,
			'help'  => isset( $field['help'] ) ? self::text( $field['help'], 600 ) : '',
		);
		if ( ! $column ) {
			$out['tab']     = isset( $field['tab'] ) ? self::text( $field['tab'], 80 ) : '';
			$out['section'] = isset( $field['section'] ) ? self::text( $field['section'], 120 ) : '';
		}
		$out['options'] = array();
		if ( in_array( $type, self::CHOICE_TYPES, true ) ) {
			$lazy = 'radio' !== $type && isset( $field['options_load'] ) && 'lazy' === $field['options_load'] && isset( $field['options'] ) && is_callable( $field['options'] );
			if ( $lazy && self::speaks( '2.2' ) ) {
				// Loaded when the list is opened (command settings.options).
				$out['options_load'] = 'lazy';
				$out['search']       = isset( $field['search'] ) && 'server' === $field['search'] ? 'server' : 'client';
				$out['_source']      = $field['options'];
			} else {
				$out['options'] = self::options_of( $field, $lazy ? '' : null );
			}
		}
		foreach ( array( 'placeholder', 'unit' ) as $key ) {
			if ( isset( $field[ $key ] ) ) {
				$out[ $key ] = self::text( $field[ $key ], 120 );
			}
		}
		foreach ( array( 'min', 'max', 'step' ) as $key ) {
			if ( isset( $field[ $key ] ) && is_numeric( $field[ $key ] ) ) {
				$out[ $key ] = $field[ $key ] + 0;
			}
		}
		foreach ( array( 'maxlength', 'rows' ) as $key ) {
			if ( isset( $field[ $key ] ) && (int) $field[ $key ] > 0 ) {
				$out[ $key ] = (int) $field[ $key ];
			}
		}
		foreach ( array( 'required', 'readonly' ) as $key ) {
			if ( ! empty( $field[ $key ] ) ) {
				$out[ $key ] = true;
			}
		}
		if ( isset( $field['width'] ) && in_array( $field['width'], array( 'half', 'full' ), true ) ) {
			$out['width'] = $field['width'];
		}
		// Hints at a field (interface 2.4): what the provider says about the stored value, and for
		// a colour the contrast to another colour, which Lighthouse checks while it is changed.
		if ( ! $column && self::speaks( '2.4' ) ) {
			$notice = isset( $field['notice'] ) ? $field['notice'] : null;
			if ( is_string( $notice ) ) {
				$notice = array( 'text' => $notice );
			}
			if ( is_array( $notice ) && isset( $notice['text'] ) && '' !== trim( self::text( $notice['text'] ) ) ) {
				$out['notice'] = array(
					'level' => isset( $notice['level'] ) && 'warning' === $notice['level'] ? 'warning' : 'info',
					'text'  => trim( self::text( $notice['text'] ) ),
				);
			}
			$contrast = isset( $field['contrast'] ) && is_array( $field['contrast'] ) ? $field['contrast'] : array();
			if ( 'color' === $type && isset( $contrast['with'] ) && is_string( $contrast['with'] ) && $contrast['with'] !== $field['key'] && preg_match( '/^[A-Za-z0-9_.\-]{1,80}$/', $contrast['with'] ) ) {
				$min             = isset( $contrast['min'] ) && is_numeric( $contrast['min'] ) ? (float) $contrast['min'] : 4.5;
				$out['contrast'] = array(
					'with' => $contrast['with'],
					'min'  => round( min( 21, max( 1, $min ) ), 1 ),
				);
			}
		}
		if ( $column ) {
			// A cell shown only while another cell of its row has a value, or a choice with a tag.
			if ( isset( $field['show_if'] ) && is_array( $field['show_if'] ) && isset( $field['show_if']['column'] ) && is_string( $field['show_if']['column'] ) ) {
				$rule = array( 'column' => $field['show_if']['column'] );
				if ( isset( $field['show_if']['tag'] ) ) {
					$rule['tags'] = array_values( array_map( 'strval', is_array( $field['show_if']['tag'] ) ? $field['show_if']['tag'] : array( $field['show_if']['tag'] ) ) );
				} else {
					$is             = isset( $field['show_if']['is'] ) ? $field['show_if']['is'] : true;
					$rule['values'] = array();
					foreach ( is_array( $is ) ? $is : array( $is ) as $v ) {
						$rule['values'][] = is_bool( $v ) ? ( $v ? '1' : '0' ) : (string) $v;
					}
				}
				$out['show_if'] = $rule;
			}
			return $out;
		}
		// Shown only while another field has one of the given values.
		if ( isset( $field['show_if'] ) && is_array( $field['show_if'] ) && isset( $field['show_if']['field'] ) && is_string( $field['show_if']['field'] ) ) {
			$is     = isset( $field['show_if']['is'] ) ? $field['show_if']['is'] : true;
			$values = array();
			foreach ( is_array( $is ) ? $is : array( $is ) as $v ) {
				$values[] = is_bool( $v ) ? ( $v ? '1' : '0' ) : (string) $v;
			}
			$out['show_if'] = array(
				'field'  => $field['show_if']['field'],
				'values' => $values,
			);
		}
		if ( 'info' === $type ) {
			$out['readonly'] = true;
		}
		if ( 'action' === $type ) {
			// Never saved: the field has no value and cannot be part of the values sent.
			$out['readonly'] = true;
			$out['button']   = isset( $field['button'] ) ? self::text( $field['button'], 60 ) : $out['label'];
			$out['danger']   = ! empty( $field['danger'] );
			if ( isset( $field['confirm'] ) ) {
				$out['confirm'] = self::text( $field['confirm'], 300 );
			}
			$out['_run'] = $field['run'];
			if ( isset( $field['upload'] ) ) {
				$upload     = is_array( $field['upload'] ) ? $field['upload'] : array();
				$extensions = isset( $upload['extensions'] ) && is_array( $upload['extensions'] ) ? array_map( 'strtolower', array_map( 'strval', $upload['extensions'] ) ) : self::FILE_EXTENSIONS;
				$extensions = array_values( array_intersect( self::FILE_EXTENSIONS, $extensions ) );
				$max        = isset( $upload['max_bytes'] ) ? (int) $upload['max_bytes'] : self::MAX_FILE;
				if ( ! $extensions ) {
					return null;
				}
				$out['upload'] = array(
					'extensions' => $extensions,
					'max_bytes'  => max( 1, min( self::MAX_FILE, $max ) ),
					'required'   => ! isset( $upload['required'] ) || (bool) $upload['required'],
				);
			}
			if ( ! empty( $field['download'] ) ) {
				$out['download'] = true;
			}
		}
		if ( 'rows' === $type ) {
			$columns = array();
			foreach ( isset( $field['columns'] ) ? (array) $field['columns'] : array() as $raw ) {
				$col = self::field_of( $raw, true );
				if ( $col && ! isset( $columns[ $col['key'] ] ) && count( $columns ) < 20 ) {
					$columns[ $col['key'] ] = $col;
				}
			}
			if ( ! $columns ) {
				return null;
			}
			$out['columns']  = $columns;
			$out['sortable'] = ! empty( $field['sortable'] );
			$max             = isset( $field['max_rows'] ) ? (int) $field['max_rows'] : self::MAX_ROWS;
			$out['max_rows'] = max( 1, min( self::MAX_ROWS, $max ) );
			$out['min_rows'] = isset( $field['min_rows'] ) ? max( 0, min( $out['max_rows'], (int) $field['min_rows'] ) ) : 0;
			$out['unique']   = array_values( array_intersect( array_map( 'strval', isset( $field['unique'] ) ? (array) $field['unique'] : array() ), array_keys( $columns ) ) );
			if ( isset( $field['add_label'] ) ) {
				$out['add_label'] = self::text( $field['add_label'], 80 );
			}
		}
		return $out;
	}

	/**
	 * Collects and normalises the registered providers.
	 *
	 * @return array<string,array>
	 */
	private static function providers() {
		/**
		 * Filters the settings providers offered to Lighthouse.
		 *
		 * @param array  $providers Providers keyed by a slug.
		 * @param string $api       Version of the interface for this request (from 2.2 on; a
		 *                          provider describes what it holds in the form this version knows).
		 */
		$raw       = apply_filters( 'lighthouse_connector_settings', array(), self::$api );
		$providers = array();
		foreach ( (array) $raw as $slug => $def ) {
			if ( count( $providers ) >= self::MAX_PROVIDERS ) {
				break;
			}
			if ( ! is_string( $slug ) || ! is_array( $def ) || empty( $def['fields'] ) || ! isset( $def['get'], $def['set'] ) || ! is_callable( $def['get'] ) || ! is_callable( $def['set'] ) ) {
				continue;
			}
			$slug   = sanitize_key( $slug );
			$fields = array();
			foreach ( (array) $def['fields'] as $field ) {
				$field = self::field_of( $field );
				if ( $field && count( $fields ) < self::MAX_FIELDS ) {
					$fields[ $field['key'] ] = $field;
				}
			}
			if ( ! $fields || '' === $slug ) {
				continue;
			}

			// Tabs: declared ones in their order; a field may name a tab that was not declared.
			$tabs = array();
			foreach ( isset( $def['tabs'] ) ? (array) $def['tabs'] : array() as $key => $tab ) {
				$tab_key = is_array( $tab ) && isset( $tab['key'] ) ? (string) $tab['key'] : ( is_string( $key ) ? $key : '' );
				if ( '' === $tab_key ) {
					continue;
				}
				$tabs[ $tab_key ] = array(
					'key'   => self::text( $tab_key, 80 ),
					'label' => self::text( is_array( $tab ) ? ( isset( $tab['label'] ) ? $tab['label'] : $tab_key ) : $tab ),
				);
			}
			// Sections: declared ones carry a label, a tab and a description; otherwise the text on the field is the heading.
			$sections = array();
			foreach ( isset( $def['sections'] ) ? (array) $def['sections'] : array() as $key => $section ) {
				$section_key = is_array( $section ) && isset( $section['key'] ) ? (string) $section['key'] : ( is_string( $key ) ? $key : '' );
				if ( '' === $section_key ) {
					continue;
				}
				$sections[ $section_key ] = array(
					'key'         => self::text( $section_key, 120 ),
					'label'       => self::text( is_array( $section ) ? ( isset( $section['label'] ) ? $section['label'] : $section_key ) : $section ),
					'tab'         => is_array( $section ) && isset( $section['tab'] ) ? self::text( $section['tab'], 80 ) : '',
					'description' => is_array( $section ) && isset( $section['description'] ) ? self::text( $section['description'], 600 ) : '',
				);
			}
			foreach ( $fields as $key => $field ) {
				if ( '' !== $field['section'] && ! isset( $sections[ $field['section'] ] ) ) {
					$sections[ $field['section'] ] = array(
						'key'         => $field['section'],
						'label'       => $field['section'],
						'tab'         => $field['tab'],
						'description' => '',
					);
				}
				// A field follows the tab of its section unless it names one itself.
				if ( '' === $field['tab'] && '' !== $field['section'] ) {
					$fields[ $key ]['tab'] = $sections[ $field['section'] ]['tab'];
				}
				if ( '' !== $fields[ $key ]['tab'] && ! isset( $tabs[ $fields[ $key ]['tab'] ] ) ) {
					$tabs[ $fields[ $key ]['tab'] ] = array(
						'key'   => $fields[ $key ]['tab'],
						'label' => $fields[ $key ]['tab'],
					);
				}
			}

			$plugin             = self::plugin_of( $slug, $def );
			$title              = isset( $def['title'] ) ? self::text( $def['title'] ) : $slug;
			$providers[ $slug ] = array(
				// Shown under the name WordPress shows for the plugin.
				'title'       => $plugin ? $plugin['name'] : $title,
				'plugin'      => $plugin,
				'description' => isset( $def['description'] ) ? self::text( $def['description'], 600 ) : '',
				'tabs'        => array_values( $tabs ),
				'sections'    => array_values( $sections ),
				'fields'      => $fields,
				'get'         => $def['get'],
				'set'         => $def['set'],
				// Names and states of given values of choices loaded on demand (interface 2.2).
				'describe'    => isset( $def['describe'] ) && is_callable( $def['describe'] ) ? $def['describe'] : null,
				// The privacy report of the plugin in the structure "privacy-report/1" (interface 2.4).
				'privacy'     => isset( $def['privacy'] ) && is_callable( $def['privacy'] ) ? $def['privacy'] : null,
			);
		}
		return $providers;
	}

	/**
	 * Brings a stored value into the shape of its field type.
	 *
	 * @param array $field Field definition.
	 * @param mixed $value Raw value.
	 * @return mixed
	 */
	private static function shape( array $field, $value ) {
		switch ( $field['type'] ) {
			case 'bool':
				return (bool) $value;
			case 'number':
				return is_numeric( $value ) ? $value + 0 : 0;
			case 'multiselect':
			case 'checkboxes':
			case 'list':
				return array_values( array_map( 'strval', array_filter( (array) $value, 'is_scalar' ) ) );
			case 'rows':
				$rows = array();
				foreach ( is_array( $value ) ? array_values( $value ) : array() as $row ) {
					$cells = array();
					foreach ( $field['columns'] as $key => $column ) {
						$cells[ $key ] = self::shape( $column, is_array( $row ) && isset( $row[ $key ] ) ? $row[ $key ] : null );
					}
					$rows[] = $cells;
				}
				return $rows;
			default:
				return is_scalar( $value ) ? (string) $value : '';
		}
	}

	/**
	 * The values of a choice loaded on demand that a field or column holds.
	 *
	 * @param array $field  Field.
	 * @param mixed $value  Shaped value of the field.
	 * @param string $column Column of a "rows" field, or "".
	 * @return string[]
	 */
	private static function chosen( array $field, $value, $column = '' ) {
		if ( '' !== $column ) {
			$out = array();
			foreach ( (array) $value as $row ) {
				if ( isset( $row[ $column ] ) && '' !== (string) $row[ $column ] ) {
					$out[] = (string) $row[ $column ];
				}
			}
			return array_values( array_unique( $out ) );
		}
		if ( is_array( $value ) ) {
			return array_values( array_unique( array_map( 'strval', $value ) ) );
		}
		return '' === (string) $value ? array() : array( (string) $value );
	}

	/**
	 * Entries for given values of a choice loaded on demand, as the provider describes them.
	 *
	 * @param array  $provider Provider.
	 * @param string $key      Field key.
	 * @param array  $values   Values.
	 * @param string $column   Column of a "rows" field, or "".
	 * @return array|null Entries keyed by value; null when the provider cannot describe values.
	 */
	private static function labels( array $provider, $key, array $values, $column = '' ) {
		if ( ! $provider['describe'] ) {
			return null;
		}
		if ( ! $values ) {
			return array();
		}
		$out = array();
		foreach ( self::choices_of( call_user_func( $provider['describe'], $key, $values, $column ) ) as $entry ) {
			if ( in_array( $entry['value'], $values, true ) ) {
				$out[ $entry['value'] ] = $entry;
			}
		}
		return $out;
	}

	/**
	 * A field as Lighthouse gets it: without internal parts, with names for values loaded on demand.
	 *
	 * @param array $provider Provider.
	 * @param array $field    Field with its value.
	 * @return array
	 */
	private static function public_field( array $provider, array $field ) {
		unset( $field['_run'] );
		if ( 'action' === $field['type'] ) {
			$field['value'] = null;
		}
		if ( isset( $field['_source'] ) ) {
			unset( $field['_source'] );
			$labels          = self::labels( $provider, $field['key'], self::chosen( $field, $field['value'] ) );
			$field['labels'] = null === $labels ? array() : array_values( $labels );
		}
		if ( 'rows' === $field['type'] ) {
			foreach ( $field['columns'] as $key => $column ) {
				if ( isset( $column['_source'] ) ) {
					unset( $column['_source'] );
					$labels           = self::labels( $provider, $field['key'], self::chosen( $field, $field['value'], $key ), $key );
					$column['labels'] = null === $labels ? array() : array_values( $labels );
				}
				$field['columns'][ $key ] = $column;
			}
			$field['columns'] = array_values( $field['columns'] );
		}
		return $field;
	}

	/**
	 * Describes one provider including its current values.
	 *
	 * @param string $slug     Provider slug.
	 * @param array  $provider Provider.
	 * @return array
	 */
	private static function describe_one( $slug, array $provider ) {
		$stored = (array) call_user_func( $provider['get'] );
		$fields = array();
		$state  = array();
		foreach ( $provider['fields'] as $key => $field ) {
			$raw = isset( $stored[ $key ] ) ? $stored[ $key ] : null;
			if ( 'secret' === $field['type'] ) {
				// Secrets stay on the site: only whether one is set is reported.
				$field['has_value'] = is_string( $raw ) && '' !== $raw;
				$field['value']     = null;
				$state[ $key ]      = $field['has_value'] ? hash( 'sha256', $raw ) : '';
			} else {
				$field['value'] = self::shape( $field, $raw );
				// What only shows a state (last sync, licence) may change at any time without
				// touching what is saved; it does not count as a change in between.
				if ( empty( $field['readonly'] ) ) {
					$state[ $key ] = $field['value'];
				}
			}
			$fields[] = self::public_field( $provider, $field );
		}
		return array(
			'slug'        => $slug,
			'title'       => $provider['title'],
			'plugin'      => $provider['plugin'],
			'description' => $provider['description'],
			'tabs'        => $provider['tabs'],
			'sections'    => $provider['sections'],
			'fields'      => $fields,
			// Lighthouse sends this hash back when saving; a mismatch means somebody changed the settings meanwhile.
			'hash'        => hash( 'sha256', wp_json_encode( $state ) ),
		);
	}

	/**
	 * Names a provider without reading its settings.
	 *
	 * @param string $slug     Provider slug.
	 * @param array  $provider Provider definition.
	 * @return array
	 */
	private static function index_one( $slug, array $provider ) {
		return array(
			'slug'        => $slug,
			'title'       => $provider['title'],
			'plugin'      => $provider['plugin'],
			'description' => $provider['description'],
			'partial'     => true,
		);
	}

	/**
	 * Lists all providers with their fields and values.
	 *
	 * @return array|WP_Error
	 */
	public static function describe( array $args = array() ) {
		if ( ! self::$open ) {
			return new WP_Error( 'lhc_forbidden', __( 'The settings are only reachable through Lighthouse.', 'lighthouse-connector' ) );
		}
		self::negotiate( $args );
		// index: the plugins only, without reading their settings; only: the settings of one plugin.
		$index = ! empty( $args['index'] );
		$only  = isset( $args['only'] ) && is_string( $args['only'] ) ? sanitize_key( $args['only'] ) : '';
		$out   = array();
		foreach ( self::providers() as $slug => $provider ) {
			if ( '' !== $only && $slug !== $only ) {
				continue;
			}
			$out[] = $index ? self::index_one( $slug, $provider ) : self::describe_one( $slug, $provider );
		}
		return array(
			// The version the forms are described in for this request.
			'interface' => self::$api,
			'providers' => $out,
		);
	}

	/**
	 * Hands out the privacy reports of the plugins (interface 2.4): the structured report of
	 * every provider that has one, and the settings forms of the others, in which Lighthouse
	 * looks for a privacy tab. Nothing is saved; the reports name kinds of data, no person.
	 *
	 * @param array $args Command arguments.
	 * @return array|WP_Error
	 */
	public static function privacy_reports( array $args = array() ) {
		if ( ! self::$open ) {
			return new WP_Error( 'lhc_forbidden', __( 'The settings are only reachable through Lighthouse.', 'lighthouse-connector' ) );
		}
		self::negotiate( $args );
		$reports = array();
		$forms   = array();
		foreach ( self::providers() as $slug => $provider ) {
			$report = $provider['privacy'] && self::speaks( '2.4' ) ? call_user_func( $provider['privacy'] ) : null;
			if ( ! is_array( $report ) || ! isset( $report['schema'] ) || ! is_string( $report['schema'] ) ) {
				// No structured report: the form goes out as it is, a privacy tab included.
				if ( ! $provider['privacy'] ) {
					$forms[] = self::describe_one( $slug, $provider );
				}
				continue;
			}
			// What the plugin left open about the site is filled in here.
			if ( empty( $report['installation'] ) ) {
				$report['installation'] = home_url();
			}
			if ( empty( $report['created'] ) ) {
				$report['created'] = wp_date( 'c' );
			}
			if ( empty( $report['version'] ) && $provider['plugin'] ) {
				$report['version'] = (string) $provider['plugin']['version'];
			}
			$json = wp_json_encode( $report );
			if ( false === $json || strlen( $json ) > LHC_Privacy_Report::MAX_BYTES ) {
				continue;
			}
			$reports[] = array(
				'slug'    => $slug,
				'title'   => $provider['title'],
				'version' => $provider['plugin'] ? (string) $provider['plugin']['version'] : (string) $report['version'],
				'report'  => $report,
			);
		}
		return array(
			'interface' => self::$api,
			'reports'   => $reports,
			'providers' => $forms,
		);
	}

	/**
	 * Checks one value against its field.
	 *
	 * @param array      $field    Field definition.
	 * @param mixed      $value    Value sent by Lighthouse.
	 * @param array|null $provider Provider, for choices loaded on demand.
	 * @param mixed      $current  Stored value in shape, for values that may stay but not be chosen anew.
	 * @return mixed|WP_Error The clean value, or null when nothing is to be changed.
	 */
	private static function clean( array $field, $value, $provider = null, $current = null ) {
		$label   = $field['label'];
		$allowed = wp_list_pluck( $field['options'], 'value' );
		$string  = is_scalar( $value ) ? (string) $value : '';
		if ( is_string( $value ) && strlen( $value ) > self::MAX_TEXT ) {
			return new WP_Error( 'lhc_value', sprintf( __( '“%s”: The value is too long.', 'lighthouse-connector' ), $label ) );
		}
		switch ( $field['type'] ) {
			case 'bool':
				return (bool) $value;
			case 'number':
				if ( ! is_numeric( $value ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects a number.', 'lighthouse-connector' ), $label ) );
				}
				$number = $value + 0;
				if ( ( isset( $field['min'] ) && $number < $field['min'] ) || ( isset( $field['max'] ) && $number > $field['max'] ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s”: The value is out of the allowed range.', 'lighthouse-connector' ), $label ) );
				}
				return $number;
			case 'select':
			case 'radio':
				$empty_ok = isset( $field['_source'] ) || in_array( '', $allowed, true );
				if ( ! is_scalar( $value ) || ( '' === $string ? ! $empty_ok : ! self::choices_allowed( $field, array( $string ), $provider, $current ) ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s”: The value is not allowed.', 'lighthouse-connector' ), $label ) );
				}
				return $string;
			case 'multiselect':
			case 'checkboxes':
				$list = array_values( array_unique( array_map( 'strval', array_filter( (array) $value, 'is_scalar' ) ) ) );
				if ( count( $list ) > self::MAX_OPTIONS || ! self::choices_allowed( $field, $list, $provider, $current ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s”: A value is not allowed.', 'lighthouse-connector' ), $label ) );
				}
				return $list;
			case 'rows':
				return self::clean_rows( $field, $value, $provider, $current );
			case 'list':
				$list = array();
				foreach ( array_filter( (array) $value, 'is_scalar' ) as $item ) {
					$item = sanitize_text_field( (string) $item );
					if ( '' !== $item ) {
						$list[] = $item;
					}
				}
				if ( count( $list ) > self::MAX_LIST ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s”: Too many entries.', 'lighthouse-connector' ), $label ) );
				}
				return $list;
			case 'secret':
				// An empty secret means "keep the stored one".
				return is_string( $value ) && '' !== $value ? $value : null;
			case 'textarea':
				$clean = sanitize_textarea_field( $string );
				break;
			case 'code':
				// Kept as written apart from invalid characters; the plugin decides what it accepts.
				$clean = wp_check_invalid_utf8( $string );
				break;
			case 'email':
				$clean = sanitize_text_field( $string );
				if ( '' !== $clean && ! is_email( $clean ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects an email address.', 'lighthouse-connector' ), $label ) );
				}
				break;
			case 'url':
				$clean = '' === trim( $string ) ? '' : esc_url_raw( trim( $string ), array( 'http', 'https' ) );
				if ( '' !== trim( $string ) && '' === $clean ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects an address with http or https.', 'lighthouse-connector' ), $label ) );
				}
				break;
			case 'color':
				$clean = strtolower( trim( $string ) );
				if ( '' !== $clean && ! preg_match( '/^#[0-9a-f]{6}$/', $clean ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects a colour such as #1a2b3c.', 'lighthouse-connector' ), $label ) );
				}
				break;
			case 'date':
				$clean = trim( $string );
				$parts = explode( '-', $clean );
				if ( '' !== $clean && ( ! preg_match( '/^\d{4}-\d{2}-\d{2}$/', $clean ) || ! checkdate( (int) $parts[1], (int) $parts[2], (int) $parts[0] ) ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects a date (YYYY-MM-DD).', 'lighthouse-connector' ), $label ) );
				}
				break;
			case 'time':
				$clean = trim( $string );
				if ( '' !== $clean && ! preg_match( '/^([01]\d|2[0-3]):[0-5]\d$/', $clean ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects a time (HH:MM).', 'lighthouse-connector' ), $label ) );
				}
				break;
			default:
				$clean = sanitize_text_field( $string );
		}
		if ( isset( $field['maxlength'] ) && ( function_exists( 'mb_strlen' ) ? mb_strlen( $clean ) : strlen( $clean ) ) > $field['maxlength'] ) {
			return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”: at most %2$d characters.', 'lighthouse-connector' ), $label, $field['maxlength'] ) );
		}
		return $clean;
	}

	/**
	 * Whether values of a choice may be saved: known to the field, and not newly chosen if the
	 * provider marks them orphaned. Values of choices loaded on demand are checked through the
	 * provider's describe function; without one the provider checks them in "set".
	 *
	 * @param array      $field    Field or column.
	 * @param string[]   $values   Values.
	 * @param array|null $provider Provider.
	 * @param mixed      $current  Stored value of the field in shape.
	 * @param string     $key      Field key when $field is a column.
	 * @param string     $column   Column key, or "".
	 * @return bool
	 */
	private static function choices_allowed( array $field, array $values, $provider, $current, $key = '', $column = '' ) {
		$values = array_values( array_filter( $values, 'strlen' ) );
		if ( ! $values ) {
			// An empty choice is allowed where the field offers it or loads its values on demand.
			return true;
		}
		$entries = self::known_choices( $field, $values, $provider, '' === $key ? $field['key'] : $key, $column );
		if ( null === $entries ) {
			return true;
		}
		$before = null === $current ? array() : ( '' === $column ? self::chosen( $field, $current ) : $current );
		foreach ( $values as $v ) {
			if ( ! isset( $entries[ $v ] ) ) {
				return false;
			}
			if ( isset( $entries[ $v ]['state'] ) && 'orphaned' === $entries[ $v ]['state'] && ! in_array( $v, $before, true ) ) {
				return false;
			}
		}
		return true;
	}

	/**
	 * The entries a choice knows for given values, keyed by value; null when the provider of a
	 * choice loaded on demand cannot describe values.
	 *
	 * @param array      $field    Field or column.
	 * @param string[]   $values   Values.
	 * @param array|null $provider Provider.
	 * @param string     $key      Field key.
	 * @param string     $column   Column key, or "".
	 * @return array|null
	 */
	private static function known_choices( array $field, array $values, $provider, $key, $column ) {
		if ( isset( $field['_source'] ) ) {
			return $provider ? self::labels( $provider, $key, $values, $column ) : null;
		}
		$entries = array();
		foreach ( $field['options'] as $option ) {
			$entries[ $option['value'] ] = $option;
		}
		return $entries;
	}

	/**
	 * Checks a list of rows: every cell like a field of its type, choices against their column,
	 * hidden cells emptied, empty rows dropped, limits and unique columns.
	 *
	 * @param array      $field    Field of type "rows".
	 * @param mixed      $value    Rows sent by Lighthouse.
	 * @param array|null $provider Provider.
	 * @param mixed      $current  Stored rows in shape.
	 * @return array|WP_Error
	 */
	private static function clean_rows( array $field, $value, $provider, $current ) {
		$label   = $field['label'];
		$columns = $field['columns'];
		if ( ! is_array( $value ) || count( $value ) > self::MAX_ROWS * 2 ) {
			return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects a list of rows.', 'lighthouse-connector' ), $label ) );
		}
		$rows = array();
		foreach ( array_values( $value ) as $i => $row ) {
			if ( ! is_array( $row ) ) {
				return new WP_Error( 'lhc_value', sprintf( __( '“%s” expects a list of rows.', 'lighthouse-connector' ), $label ) );
			}
			$cells = array();
			foreach ( $columns as $key => $column ) {
				$raw = isset( $row[ $key ] ) ? $row[ $key ] : null;
				if ( null === $raw || ( is_string( $raw ) && '' === trim( $raw ) ) ) {
					$cells[ $key ] = 'bool' === $column['type'] ? false : '';
					continue;
				}
				if ( 'select' === $column['type'] ) {
					if ( ! is_scalar( $raw ) ) {
						return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”, row %2$d: “%3$s” is not allowed.', 'lighthouse-connector' ), $label, $i + 1, $column['label'] ) );
					}
					$cells[ $key ] = (string) $raw;
					continue;
				}
				$clean = self::clean( $column, $raw );
				if ( is_wp_error( $clean ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”, row %2$d: %3$s', 'lighthouse-connector' ), $label, $i + 1, $clean->get_error_message() ) );
				}
				$cells[ $key ] = $clean;
			}
			$rows[] = $cells;
		}

		// Choices per column, all values of a column at once.
		$known  = array();
		$before = null === $current ? array() : $current;
		foreach ( $columns as $key => $column ) {
			if ( 'select' !== $column['type'] ) {
				continue;
			}
			$values        = self::chosen( $field, $rows, $key );
			$known[ $key ] = self::known_choices( $column, $values, $provider, $field['key'], $key );
			if ( ! self::choices_allowed( $column, $values, $provider, self::chosen( $field, $before, $key ), $field['key'], $key ) ) {
				return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”, column “%2$s”: The value is not allowed.', 'lighthouse-connector' ), $label, $column['label'] ) );
			}
		}

		$out  = array();
		$seen = array();
		foreach ( $rows as $i => $cells ) {
			foreach ( $columns as $key => $column ) {
				if ( isset( $column['show_if'] ) && ! self::cell_shown( $column['show_if'], $cells, $known ) ) {
					$cells[ $key ] = 'bool' === $column['type'] ? false : '';
				}
			}
			$empty = true;
			foreach ( $cells as $cell ) {
				$empty = $empty && ( '' === $cell || false === $cell );
			}
			if ( $empty ) {
				continue;
			}
			foreach ( $columns as $key => $column ) {
				$shown = ! isset( $column['show_if'] ) || self::cell_shown( $column['show_if'], $cells, $known );
				if ( ! empty( $column['required'] ) && $shown && '' === $cells[ $key ] ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”, row %2$d: “%3$s” must not be empty.', 'lighthouse-connector' ), $label, count( $out ) + 1, $column['label'] ) );
				}
			}
			if ( $field['unique'] ) {
				$combo = array();
				foreach ( $field['unique'] as $key ) {
					$combo[] = is_bool( $cells[ $key ] ) ? ( $cells[ $key ] ? '1' : '0' ) : (string) $cells[ $key ];
				}
				$id = wp_json_encode( $combo );
				if ( isset( $seen[ $id ] ) ) {
					return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”: row %2$d duplicates row %3$d.', 'lighthouse-connector' ), $label, count( $out ) + 1, $seen[ $id ] ) );
				}
				$seen[ $id ] = count( $out ) + 1;
			}
			$out[] = $cells;
		}
		if ( count( $out ) > $field['max_rows'] ) {
			return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”: at most %2$d rows.', 'lighthouse-connector' ), $label, $field['max_rows'] ) );
		}
		if ( count( $out ) < $field['min_rows'] ) {
			return new WP_Error( 'lhc_value', sprintf( __( '“%1$s”: at least %2$d rows.', 'lighthouse-connector' ), $label, $field['min_rows'] ) );
		}
		return $out;
	}

	/**
	 * Whether a cell is shown: another cell of its row has one of the given values, or the
	 * choice in it carries one of the given tags.
	 *
	 * @param array $rule  show_if of the column.
	 * @param array $cells Cells of the row.
	 * @param array $known Known choices per column.
	 * @return bool
	 */
	private static function cell_shown( array $rule, array $cells, array $known ) {
		$other = isset( $cells[ $rule['column'] ] ) ? $cells[ $rule['column'] ] : '';
		if ( isset( $rule['tags'] ) ) {
			$entries = isset( $known[ $rule['column'] ] ) && is_array( $known[ $rule['column'] ] ) ? $known[ $rule['column'] ] : array();
			$tag     = isset( $entries[ (string) $other ]['tag'] ) ? $entries[ (string) $other ]['tag'] : null;
			return null !== $tag && in_array( $tag, $rule['tags'], true );
		}
		$value = is_bool( $other ) ? ( $other ? '1' : '0' ) : (string) $other;
		return in_array( $value, $rule['values'], true );
	}

	/**
	 * Loads the choices of a field or column loaded on demand (command settings.options).
	 *
	 * @param array $args Command arguments: slug, field, column, query, api.
	 * @return array|WP_Error
	 */
	public static function options( array $args ) {
		if ( ! self::$open ) {
			return new WP_Error( 'lhc_forbidden', __( 'The settings are only reachable through Lighthouse.', 'lighthouse-connector' ) );
		}
		self::negotiate( $args );
		$slug      = isset( $args['slug'] ) ? sanitize_key( (string) $args['slug'] ) : '';
		$key       = isset( $args['field'] ) ? (string) $args['field'] : '';
		$column    = isset( $args['column'] ) ? (string) $args['column'] : '';
		$query     = isset( $args['query'] ) ? self::text( $args['query'], 120 ) : '';
		$providers = self::providers();
		if ( ! isset( $providers[ $slug ]['fields'][ $key ] ) ) {
			return new WP_Error( 'lhc_missing', __( 'There is no choice for this field.', 'lighthouse-connector' ) );
		}
		$field = $providers[ $slug ]['fields'][ $key ];
		if ( '' !== $column ) {
			if ( 'rows' !== $field['type'] || ! isset( $field['columns'][ $column ] ) ) {
				return new WP_Error( 'lhc_missing', __( 'There is no choice for this field.', 'lighthouse-connector' ) );
			}
			$field = $field['columns'][ $column ];
		}
		if ( ! in_array( $field['type'], self::CHOICE_TYPES, true ) ) {
			return new WP_Error( 'lhc_missing', __( 'There is no choice for this field.', 'lighthouse-connector' ) );
		}
		$options = isset( $field['_source'] ) ? self::choices_of( call_user_func( $field['_source'], $query ) ) : $field['options'];
		return array( 'options' => $options );
	}

	/**
	 * Validates and saves values of one provider.
	 *
	 * @param array $args Command arguments: slug, values, base_hash.
	 * @return array|WP_Error
	 */
	public static function apply( array $args ) {
		if ( ! self::$open ) {
			return new WP_Error( 'lhc_forbidden', __( 'The settings are only reachable through Lighthouse.', 'lighthouse-connector' ) );
		}
		// Saved in the form the values were read in.
		self::negotiate( $args );
		$slug      = isset( $args['slug'] ) ? sanitize_key( (string) $args['slug'] ) : '';
		$values    = isset( $args['values'] ) && is_array( $args['values'] ) ? $args['values'] : array();
		$providers = self::providers();
		if ( ! isset( $providers[ $slug ] ) ) {
			return new WP_Error( 'lhc_missing', __( 'No settings are available for this plugin.', 'lighthouse-connector' ) );
		}
		$provider = $providers[ $slug ];
		$current  = self::describe_one( $slug, $provider );
		if ( ! isset( $args['base_hash'] ) || ! hash_equals( $current['hash'], (string) $args['base_hash'] ) ) {
			return new WP_Error( 'lhc_conflict', __( 'The settings were changed on the site in the meantime. Please reload.', 'lighthouse-connector' ) );
		}

		$before = array();
		foreach ( $current['fields'] as $f ) {
			$before[ $f['key'] ] = isset( $f['value'] ) ? $f['value'] : null;
		}
		$clean = array();
		foreach ( $values as $key => $value ) {
			if ( ! is_string( $key ) || ! isset( $provider['fields'][ $key ] ) ) {
				return new WP_Error( 'lhc_field', sprintf( __( 'Unknown field: %s', 'lighthouse-connector' ), sanitize_text_field( (string) $key ) ) );
			}
			$field = $provider['fields'][ $key ];
			if ( ! empty( $field['readonly'] ) ) {
				return new WP_Error( 'lhc_field', sprintf( __( '“%s” cannot be changed.', 'lighthouse-connector' ), $field['label'] ) );
			}
			$result = self::clean( $field, $value, $provider, isset( $before[ $key ] ) ? $before[ $key ] : null );
			if ( is_wp_error( $result ) ) {
				return $result;
			}
			if ( null === $result ) {
				continue;
			}
			if ( ! empty( $field['required'] ) && ( '' === $result || array() === $result ) ) {
				return new WP_Error( 'lhc_value', sprintf( __( '“%s” must not be empty.', 'lighthouse-connector' ), $field['label'] ) );
			}
			$clean[ $key ] = $result;
		}
		if ( ! $clean ) {
			return new WP_Error( 'lhc_value', __( 'Nothing was changed.', 'lighthouse-connector' ) );
		}
		$result = call_user_func( $provider['set'], $clean );
		if ( is_wp_error( $result ) ) {
			return new WP_Error( 'lhc_value', self::text( $result->get_error_message(), 600 ) );
		}
		$fresh          = self::providers();
		$out            = self::describe_one( $slug, $fresh[ $slug ] );
		$out['message'] = sprintf( __( 'Settings of %1$s changed: %2$s', 'lighthouse-connector' ), $provider['title'], implode( ', ', array_keys( $clean ) ) );
		$out['changed'] = array_keys( $clean );
		return $out;
	}

	/**
	 * Runs the callback of an action field. Nothing of the form is saved; the result is a
	 * message and the provider as it is afterwards.
	 *
	 * @param array $args Command arguments: slug, field.
	 * @return array|WP_Error
	 */
	public static function run_action( array $args ) {
		if ( ! self::$open ) {
			return new WP_Error( 'lhc_forbidden', __( 'The settings are only reachable through Lighthouse.', 'lighthouse-connector' ) );
		}
		self::negotiate( $args );
		$slug      = isset( $args['slug'] ) ? sanitize_key( (string) $args['slug'] ) : '';
		$key       = isset( $args['field'] ) ? (string) $args['field'] : '';
		$providers = self::providers();
		if ( ! isset( $providers[ $slug ]['fields'][ $key ] ) || 'action' !== $providers[ $slug ]['fields'][ $key ]['type'] ) {
			return new WP_Error( 'lhc_missing', __( 'This action does not exist on the site.', 'lighthouse-connector' ) );
		}
		$field = $providers[ $slug ]['fields'][ $key ];
		$file  = self::taken_file( $field, isset( $args['file'] ) ? $args['file'] : null );
		if ( is_wp_error( $file ) ) {
			return $file;
		}
		$result = isset( $field['upload'] ) ? call_user_func( $field['_run'], $file ) : call_user_func( $field['_run'] );
		if ( is_wp_error( $result ) ) {
			return new WP_Error( 'lhc_action', self::text( $result->get_error_message(), 600 ) );
		}
		$ok      = true;
		$message = '';
		if ( is_array( $result ) ) {
			$ok      = ! isset( $result['ok'] ) || (bool) $result['ok'];
			$message = isset( $result['message'] ) ? self::text( $result['message'], 600 ) : '';
		} elseif ( false === $result ) {
			$ok = false;
		} elseif ( is_scalar( $result ) && true !== $result ) {
			$message = self::text( $result, 600 );
		}
		if ( ! $ok ) {
			return new WP_Error( 'lhc_action', '' !== $message ? $message : sprintf( __( '“%s” failed.', 'lighthouse-connector' ), $field['label'] ) );
		}
		$fresh          = self::providers();
		$out            = isset( $fresh[ $slug ] ) ? self::describe_one( $slug, $fresh[ $slug ] ) : array();
		$out['message'] = '' !== $message ? $message : sprintf( __( '“%s” done.', 'lighthouse-connector' ), $field['label'] );
		$out['action']  = $key;
		if ( ! empty( $field['download'] ) && is_array( $result ) && isset( $result['file'] ) ) {
			$handed = self::handed_file( $result['file'] );
			if ( is_wp_error( $handed ) ) {
				return $handed;
			}
			$out['file'] = $handed;
		}
		return $out;
	}

	/**
	 * Extension of a file name if it is one of the data formats files are exchanged in.
	 *
	 * @param string $name File name.
	 * @return string Extension or ''.
	 */
	private static function file_extension( $name ) {
		$extension = strtolower( pathinfo( $name, PATHINFO_EXTENSION ) );
		return in_array( $extension, self::FILE_EXTENSIONS, true ) ? $extension : '';
	}

	/**
	 * The file Lighthouse sent along with an action, checked against what the field takes.
	 *
	 * @param array $field Described field.
	 * @param mixed $sent  File of the command: name and content (base64).
	 * @return array|null|WP_Error name, content, size; null without a file.
	 */
	private static function taken_file( array $field, $sent ) {
		if ( ! isset( $field['upload'] ) ) {
			return null === $sent ? null : new WP_Error( 'lhc_action', __( 'This action takes no file.', 'lighthouse-connector' ) );
		}
		if ( null === $sent ) {
			return $field['upload']['required'] ? new WP_Error( 'lhc_action', __( 'This action needs a file.', 'lighthouse-connector' ) ) : null;
		}
		$name    = is_array( $sent ) && isset( $sent['name'] ) && is_string( $sent['name'] ) ? sanitize_file_name( $sent['name'] ) : '';
		$content = is_array( $sent ) && isset( $sent['data'] ) && is_string( $sent['data'] ) ? base64_decode( $sent['data'], true ) : false; // phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_decode -- the transport of a file inside a signed command.
		if ( '' === $name || false === $content || ! in_array( self::file_extension( $name ), $field['upload']['extensions'], true ) ) {
			return new WP_Error( 'lhc_action', sprintf( __( 'The file has to be of one of these types: %s.', 'lighthouse-connector' ), implode( ', ', $field['upload']['extensions'] ) ) );
		}
		if ( strlen( $content ) > $field['upload']['max_bytes'] ) {
			return new WP_Error( 'lhc_action', sprintf( __( 'The file is larger than %s.', 'lighthouse-connector' ), size_format( $field['upload']['max_bytes'] ) ) );
		}
		return array(
			'name'    => $name,
			'content' => $content,
			'size'    => strlen( $content ),
		);
	}

	/**
	 * The file an action hands out, as it travels to Lighthouse.
	 *
	 * @param mixed $file Result of the provider: name and content.
	 * @return array|WP_Error name, size, data (base64).
	 */
	private static function handed_file( $file ) {
		$name    = is_array( $file ) && isset( $file['name'] ) && is_scalar( $file['name'] ) ? sanitize_file_name( (string) $file['name'] ) : '';
		$content = is_array( $file ) && isset( $file['content'] ) && is_string( $file['content'] ) ? $file['content'] : null;
		if ( null === $content || '' === self::file_extension( $name ) ) {
			return new WP_Error( 'lhc_action', sprintf( __( 'The file has to be of one of these types: %s.', 'lighthouse-connector' ), implode( ', ', self::FILE_EXTENSIONS ) ) );
		}
		if ( strlen( $content ) > self::MAX_FILE ) {
			return new WP_Error( 'lhc_action', sprintf( __( 'The file is larger than %s.', 'lighthouse-connector' ), size_format( self::MAX_FILE ) ) );
		}
		return array(
			'name' => substr( $name, -100 ),
			'size' => strlen( $content ),
			'data' => base64_encode( $content ), // phpcs:ignore WordPress.PHP.DiscouragedPHPFunctions.obfuscation_base64_encode -- the transport of a file inside a signed answer.
		);
	}
}
