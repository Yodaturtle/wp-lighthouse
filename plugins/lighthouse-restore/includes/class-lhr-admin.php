<?php
/**
 * The backend page under Tools and its requests. Only administrators of a single site use it.
 *
 * @package LighthouseRestore
 */

defined( 'ABSPATH' ) || exit;

/**
 * Page "WP Lighthouse Restore" and the AJAX actions behind it.
 */
class LHR_Admin {

	const SLUG = 'lighthouse-restore';

	/**
	 * Hooks into the backend.
	 */
	public static function boot() {
		add_action( 'admin_menu', array( __CLASS__, 'menu' ) );
		foreach ( array( 'begin', 'upload', 'candidates', 'pick', 'fetch', 'join', 'inspect', 'start', 'resume', 'cancel' ) as $action ) {
			add_action( 'wp_ajax_lhr_' . $action, array( __CLASS__, 'ajax_' . $action ) );
		}
	}

	/**
	 * Adds the page to Tools.
	 */
	public static function menu() {
		$hook = add_management_page( 'WP Lighthouse Restore', 'WP Lighthouse Restore', 'manage_options', self::SLUG, array( __CLASS__, 'page' ) );
		add_action( 'admin_print_styles-' . $hook, array( __CLASS__, 'assets' ) );
	}

	/**
	 * Styles and script of the page.
	 */
	public static function assets() {
		wp_enqueue_style( 'lhr-admin', plugins_url( 'assets/admin.css', LHR_FILE ), array(), LHR_VERSION );
		wp_enqueue_script( 'lhr-admin', plugins_url( 'assets/admin.js', LHR_FILE ), array(), LHR_VERSION, true );
		$state = LHR_Work::state();
		wp_localize_script(
			'lhr-admin',
			'LHR',
			array(
				'ajax'    => admin_url( 'admin-ajax.php' ),
				'nonce'   => wp_create_nonce( 'lhr' ),
				'step'    => plugins_url( 'step.php', LHR_FILE ),
				'piece'   => LHR_Source::piece_size(),
				'running' => $state && 'running' === $state['status'],
				'texts'   => self::texts(),
			)
		);
	}

	/**
	 * The texts of the page script.
	 *
	 * @return array
	 */
	private static function texts() {
		return array(
			'uploading'   => __( 'Uploading: %1$s of %2$s', 'lighthouse-restore' ),
			'downloading' => __( 'Downloading: %1$s of %2$s', 'lighthouse-restore' ),
			'joining'     => __( 'Joining the parts: %1$s of %2$s', 'lighthouse-restore' ),
			'checking'    => __( 'Checking the backup …', 'lighthouse-restore' ),
			'confirm'     => __( 'The database and the files of this site are replaced by the backup. This cannot be undone. Restore now?', 'lighthouse-restore' ),
			'yes'         => __( 'Yes', 'lighthouse-restore' ),
			'no'          => __( 'No', 'lighthouse-restore' ),
			'none'        => __( 'No backup files in wp-content.', 'lighthouse-restore' ),
			'gone'        => __( 'The restore has ended or can no longer be reached. Please open the site.', 'lighthouse-restore' ),
			'unreachable' => __( 'The step address of the plugin does not answer (%s). The server may block direct access to files of plugins.', 'lighthouse-restore' ),
			'done'        => __( 'Restore complete: %1$d files, %2$d tables, %3$d rows with addresses changed.', 'lighthouse-restore' ),
			'done_exact'  => __( 'Removed: %1$d files, %2$d tables.', 'lighthouse-restore' ),
			'login_note'  => __( 'Sign in with an account of the restored site.', 'lighthouse-restore' ),
			'encrypted'   => __( 'Encrypted', 'lighthouse-restore' ),
			'plain'       => __( 'Not encrypted', 'lighthouse-restore' ),
			'phases'      => array(
				'extract' => __( 'Unpacking the backup: %1$s %2$s of %3$s', 'lighthouse-restore' ),
				'prepare' => __( 'Preparing the site', 'lighthouse-restore' ),
				'files'   => __( 'Files: %1$d of %2$d', 'lighthouse-restore' ),
				'prune'   => __( 'Removing files the backup does not hold: %d so far', 'lighthouse-restore' ),
				'unpack'  => __( 'Unpacking the database dump', 'lighthouse-restore' ),
				'db'      => __( 'Database: %1$s of %2$s, %3$d tables', 'lighthouse-restore' ),
				'rewrite' => __( 'Addresses: table %1$d of %2$d', 'lighthouse-restore' ),
				'finish'  => __( 'Finishing', 'lighthouse-restore' ),
				'done'    => __( 'Restore complete', 'lighthouse-restore' ),
			),
			'archives'    => array(
				'database' => __( 'Database', 'lighthouse-restore' ),
				'files'    => __( 'Files', 'lighthouse-restore' ),
			),
			'errors'      => array(
				'bundle_open'    => __( 'The backup file cannot be opened.', 'lighthouse-restore' ),
				'bundle_missing' => __( 'The backup file does not hold %s.', 'lighthouse-restore' ),
				'extract_failed' => __( '%s could not be unpacked unchanged.', 'lighthouse-restore' ),
				'facts_missing'  => __( 'The backup does not say which site it is of.', 'lighthouse-restore' ),
				'maintenance'    => __( 'The maintenance file could not be written.', 'lighthouse-restore' ),
				'files_open'     => __( 'The files archive cannot be opened.', 'lighthouse-restore' ),
				'folder'         => __( 'The folder %s could not be created.', 'lighthouse-restore' ),
				'file_read'      => __( 'The file %s could not be read from the archive.', 'lighthouse-restore' ),
				'file_write'     => __( 'The file %s cannot be written.', 'lighthouse-restore' ),
				'tmp'            => __( 'No temporary file could be created.', 'lighthouse-restore' ),
				'database_open'  => __( 'The database archive cannot be opened.', 'lighthouse-restore' ),
				'no_dump'        => __( 'The database archive carries no dump.', 'lighthouse-restore' ),
				'dump_unpack'    => __( 'The dump could not be unpacked.', 'lighthouse-restore' ),
				'dump_read'      => __( 'The dump cannot be read.', 'lighthouse-restore' ),
				'dump_cut'       => __( 'The dump ends in the middle of a statement.', 'lighthouse-restore' ),
				'sql_long'       => __( 'A statement of the dump is too long.', 'lighthouse-restore' ),
				'sql_refused'    => __( 'The database refused a statement (%1$s): %2$s', 'lighthouse-restore' ),
				'after'          => __( 'The site could not be adjusted after the import: %s', 'lighthouse-restore' ),
				'table_read'     => __( 'The table %1$s could not be read: %2$s', 'lighthouse-restore' ),
				'table_change'   => __( 'The table %1$s could not be changed: %2$s', 'lighthouse-restore' ),
				'exception'      => __( 'Cancelled: %s', 'lighthouse-restore' ),
				'state'          => __( 'The restore is in an unknown state.', 'lighthouse-restore' ),
			),
		);
	}

	/**
	 * The page.
	 */
	public static function page() {
		if ( ! current_user_can( 'manage_options' ) ) {
			return;
		}
		$zip = class_exists( 'ZipArchive' );
		?>
		<div class="wrap lhr" id="lhr">
			<div class="lhr-head">
				<h1>WP Lighthouse Restore <span class="lhr-version"><?php echo esc_html( LHR_VERSION ); ?></span></h1>
				<button type="button" class="lhr-btn lhr-theme" id="lhr-theme" aria-label="<?php esc_attr_e( 'Light or dark', 'lighthouse-restore' ); ?>" title="<?php esc_attr_e( 'Light or dark', 'lighthouse-restore' ); ?>"><svg viewBox="0 0 16 16" aria-hidden="true"><path d="M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1zm0 1.5v11a5.5 5.5 0 0 1 0-11z"/></svg></button>
			</div>
			<?php if ( is_multisite() ) : ?>
				<div class="lhr-card lhr-error"><?php esc_html_e( 'Networks of sites are not supported.', 'lighthouse-restore' ); ?></div>
			<?php elseif ( ! $zip ) : ?>
				<div class="lhr-card lhr-error"><?php esc_html_e( 'The ZIP extension of PHP is missing on this server.', 'lighthouse-restore' ); ?></div>
			<?php else : ?>
			<section class="lhr-card" id="lhr-source">
				<h2><?php esc_html_e( 'Backup', 'lighthouse-restore' ); ?></h2>
				<div class="lhr-tabs" role="tablist">
					<button type="button" class="lhr-tab active" data-tab="upload"><?php esc_html_e( 'Upload', 'lighthouse-restore' ); ?></button>
					<button type="button" class="lhr-tab" data-tab="folder"><?php esc_html_e( 'From wp-content', 'lighthouse-restore' ); ?></button>
					<button type="button" class="lhr-tab" data-tab="link"><?php esc_html_e( 'Link', 'lighthouse-restore' ); ?></button>
				</div>
				<div class="lhr-pane" data-pane="upload">
					<label class="lhr-label" for="lhr-files"><?php esc_html_e( 'Backup file or all parts of a split archive (.zip.001, .zip.002, …)', 'lighthouse-restore' ); ?></label>
					<div class="lhr-row">
						<input type="file" id="lhr-files" multiple accept=".zip,.001,.002,.003,.004,.005,.006,.007,.008,.009" />
						<button type="button" class="lhr-btn primary" id="lhr-upload" disabled><?php esc_html_e( 'Upload', 'lighthouse-restore' ); ?></button>
					</div>
				</div>
				<div class="lhr-pane" data-pane="folder" hidden>
					<div class="lhr-row">
						<button type="button" class="lhr-btn" id="lhr-refresh"><?php esc_html_e( 'Refresh', 'lighthouse-restore' ); ?></button>
						<button type="button" class="lhr-btn primary" id="lhr-pick" disabled><?php esc_html_e( 'Use', 'lighthouse-restore' ); ?></button>
					</div>
					<table class="lhr-table" id="lhr-candidates">
						<thead><tr><th></th><th><?php esc_html_e( 'File', 'lighthouse-restore' ); ?></th><th><?php esc_html_e( 'Size', 'lighthouse-restore' ); ?></th><th><?php esc_html_e( 'Changed', 'lighthouse-restore' ); ?></th></tr></thead>
						<tbody></tbody>
					</table>
				</div>
				<div class="lhr-pane" data-pane="link" hidden>
					<label class="lhr-label" for="lhr-url"><?php esc_html_e( 'Share link (for example Nextcloud, SharePoint, Google Drive, Dropbox), web address or FTP address', 'lighthouse-restore' ); ?></label>
					<div class="lhr-row">
						<input type="text" class="lhr-field" id="lhr-url" placeholder="https://… / ftp://…" autocomplete="off" spellcheck="false" />
						<button type="button" class="lhr-btn primary" id="lhr-fetch" disabled><?php esc_html_e( 'Download', 'lighthouse-restore' ); ?></button>
					</div>
				</div>
				<div class="lhr-progress" id="lhr-source-progress" hidden><div class="lhr-bar"><span></span></div><p class="lhr-muted"></p></div>
			</section>

			<section class="lhr-card" id="lhr-check" hidden>
				<h2><?php esc_html_e( 'Restore', 'lighthouse-restore' ); ?></h2>
				<dl class="lhr-facts">
					<dt><?php esc_html_e( 'Site', 'lighthouse-restore' ); ?></dt><dd id="lhr-f-name"></dd>
					<dt><?php esc_html_e( 'Address of the backup', 'lighthouse-restore' ); ?></dt><dd id="lhr-f-url"></dd>
					<dt><?php esc_html_e( 'Backed up', 'lighthouse-restore' ); ?></dt><dd id="lhr-f-date"></dd>
					<dt><?php esc_html_e( 'Size', 'lighthouse-restore' ); ?></dt><dd id="lhr-f-size"></dd>
					<dt><?php esc_html_e( 'Encryption', 'lighthouse-restore' ); ?></dt><dd id="lhr-f-crypt"></dd>
					<dt><?php esc_html_e( 'Address here', 'lighthouse-restore' ); ?></dt><dd id="lhr-f-home"></dd>
				</dl>
				<div class="lhr-field-row" id="lhr-password-row" hidden>
					<label class="lhr-label" for="lhr-password"><?php esc_html_e( 'Password of the backup', 'lighthouse-restore' ); ?></label>
					<input type="password" class="lhr-field" id="lhr-password" autocomplete="off" />
				</div>
				<label class="lhr-check"><input type="checkbox" id="lhr-exact" /> <?php esc_html_e( 'Exact: remove files and tables the backup does not hold', 'lighthouse-restore' ); ?></label>
				<label class="lhr-check" id="lhr-drop-source-row" hidden><input type="checkbox" id="lhr-drop-source" checked /> <?php esc_html_e( 'Delete the backup file in wp-content afterwards', 'lighthouse-restore' ); ?></label>
				<label class="lhr-check"><input type="checkbox" id="lhr-drop-plugin" checked /> <?php esc_html_e( 'Remove this plugin afterwards', 'lighthouse-restore' ); ?></label>
				<div class="lhr-row lhr-actions">
					<button type="button" class="lhr-btn" id="lhr-cancel"><?php esc_html_e( 'Cancel', 'lighthouse-restore' ); ?></button>
					<button type="button" class="lhr-btn danger" id="lhr-start"><?php esc_html_e( 'Restore', 'lighthouse-restore' ); ?></button>
				</div>
			</section>

			<section class="lhr-card" id="lhr-run" hidden>
				<h2><?php esc_html_e( 'Progress', 'lighthouse-restore' ); ?></h2>
				<div class="lhr-progress"><div class="lhr-bar"><span></span></div><p class="lhr-muted" id="lhr-run-text"></p></div>
				<div id="lhr-result" hidden>
					<p id="lhr-result-text"></p>
					<p class="lhr-muted" id="lhr-result-note"></p>
					<div class="lhr-row">
						<a class="lhr-btn" id="lhr-home" href="#"><?php esc_html_e( 'Open site', 'lighthouse-restore' ); ?></a>
						<a class="lhr-btn primary" id="lhr-login" href="#"><?php esc_html_e( 'Sign in', 'lighthouse-restore' ); ?></a>
					</div>
				</div>
				<div class="lhr-row" id="lhr-resume-row" hidden>
					<button type="button" class="lhr-btn primary" id="lhr-resume"><?php esc_html_e( 'Continue', 'lighthouse-restore' ); ?></button>
				</div>
			</section>
			<div class="lhr-notice" id="lhr-notice" role="alert" hidden></div>
			<div class="lhr-modal" id="lhr-confirm" hidden>
				<div class="lhr-dialog" role="dialog" aria-modal="true">
					<p id="lhr-confirm-text"></p>
					<div class="lhr-row lhr-actions">
						<button type="button" class="lhr-btn" data-answer="no"></button>
						<button type="button" class="lhr-btn danger" data-answer="yes"></button>
					</div>
				</div>
			</div>
			<?php endif; ?>
		</div>
		<?php
	}

	/**
	 * Checks the request: nonce, rights, a single site.
	 */
	private static function guard() {
		check_ajax_referer( 'lhr' );
		if ( ! current_user_can( 'manage_options' ) || is_multisite() ) {
			wp_send_json_error( array( 'message' => __( 'Not allowed.', 'lighthouse-restore' ) ), 403 );
		}
	}

	/**
	 * The current state, or an error answer.
	 *
	 * @return array
	 */
	private static function current() {
		$state = LHR_Work::state();
		if ( ! $state ) {
			wp_send_json_error( array( 'message' => __( 'No restore is prepared.', 'lighthouse-restore' ) ), 409 );
		}
		return $state;
	}

	/**
	 * Answers with a result or an error and stores the state.
	 *
	 * @param array $state  State.
	 * @param mixed $result Result.
	 */
	private static function answer( array $state, $result ) {
		if ( is_wp_error( $result ) ) {
			LHR_Work::save( $state );
			wp_send_json_error( array( 'message' => $result->get_error_message() ), 400 );
		}
		LHR_Work::save( $state );
		wp_send_json_success( $result );
	}

	/**
	 * Opens a new restore; one that is running is not replaced.
	 */
	public static function ajax_begin() {
		self::guard();
		$state = LHR_Work::state();
		if ( $state && 'running' === $state['status'] ) {
			wp_send_json_error( array( 'message' => __( 'A restore is in progress.', 'lighthouse-restore' ) ), 409 );
		}
		$state = LHR_Work::create();
		if ( ! $state ) {
			wp_send_json_error( array( 'message' => __( 'No working folder could be created in wp-content.', 'lighthouse-restore' ) ), 500 );
		}
		wp_send_json_success( array( 'piece' => LHR_Source::piece_size() ) );
	}

	/**
	 * Takes one piece of an uploaded file; the piece is the body of the request.
	 */
	public static function ajax_upload() {
		self::guard();
		$state  = self::current();
		$name   = isset( $_GET['name'] ) ? sanitize_file_name( wp_unslash( (string) $_GET['name'] ) ) : '';
		$offset = isset( $_GET['offset'] ) ? (int) $_GET['offset'] : -1;
		$data   = (string) file_get_contents( 'php://input' ); // phpcs:ignore WordPress.WP.AlternativeFunctions.file_get_contents_file_get_contents -- body of the request.
		$result = LHR_Source::upload( $state, $name, $offset, $data );
		self::answer( $state, $result );
	}

	/**
	 * Lists the backup files in wp-content.
	 */
	public static function ajax_candidates() {
		self::guard();
		wp_send_json_success( LHR_Source::candidates() );
	}

	/**
	 * Takes a file of wp-content.
	 */
	public static function ajax_pick() {
		self::guard();
		$state  = self::current();
		$name   = isset( $_POST['name'] ) ? wp_unslash( (string) $_POST['name'] ) : '';
		$result = LHR_Source::pick( $state, $name );
		self::answer( $state, $result );
	}

	/**
	 * Downloads the next part of a linked file.
	 */
	public static function ajax_fetch() {
		self::guard();
		$state  = self::current();
		$url    = isset( $_POST['url'] ) ? esc_url_raw( wp_unslash( (string) $_POST['url'] ) ) : '';
		$result = LHR_Source::fetch( $state, $url );
		self::answer( $state, $result );
	}

	/**
	 * Joins the parts of a split archive, a part per request.
	 */
	public static function ajax_join() {
		self::guard();
		$state  = self::current();
		$result = LHR_Source::join( $state );
		self::answer( $state, $result );
	}

	/**
	 * Reads what the backup is of.
	 */
	public static function ajax_inspect() {
		self::guard();
		$state  = self::current();
		$result = LHR_Source::inspect( $state );
		if ( ! is_wp_error( $result ) ) {
			$result['folder'] = 'folder' === ( $state['source']['kind'] ?? '' );
		}
		self::answer( $state, $result );
	}

	/**
	 * Starts the restore and gives the token for the step address.
	 */
	public static function ajax_start() {
		self::guard();
		$state    = self::current();
		$password = isset( $_POST['password'] ) ? (string) wp_unslash( $_POST['password'] ) : ''; // phpcs:ignore WordPress.Security.ValidatedSanitizedInput.InputNotSanitized -- a password is taken as typed.
		$token    = LHR_Source::start(
			$state,
			$password,
			array(
				'exact'       => ! empty( $_POST['exact'] ),
				'drop_source' => ! empty( $_POST['drop_source'] ),
				'drop_plugin' => ! empty( $_POST['drop_plugin'] ),
			)
		);
		self::answer( $state, is_wp_error( $token ) ? $token : array( 'token' => $token ) );
	}

	/**
	 * A new token for a restore that runs, after the page was opened again.
	 */
	public static function ajax_resume() {
		self::guard();
		$state = self::current();
		if ( 'running' !== $state['status'] ) {
			wp_send_json_error( array( 'message' => __( 'No restore is in progress.', 'lighthouse-restore' ) ), 409 );
		}
		$token          = bin2hex( random_bytes( 24 ) );
		$state['token'] = hash( 'sha256', $token );
		self::answer( $state, array( 'token' => $token ) );
	}

	/**
	 * Drops a restore that has not started.
	 */
	public static function ajax_cancel() {
		self::guard();
		$state = LHR_Work::state();
		if ( $state && 'running' === $state['status'] ) {
			wp_send_json_error( array( 'message' => __( 'A restore is in progress.', 'lighthouse-restore' ) ), 409 );
		}
		LHR_Work::clear();
		wp_send_json_success( true );
	}
}
