=== WP Lighthouse Restore ===
Requires at least: 6.2
Tested up to: 7.2
Requires PHP: 8.0
Stable tag: 1.0.1
License: GPLv3 or later
License URI: https://www.gnu.org/licenses/gpl-3.0.html

Restores a backup made by Lighthouse onto this site, without a connection to Lighthouse.

== Description ==

Under Tools → WP Lighthouse Restore the backup is uploaded in pieces, taken from a file in the
wp-content folder, or downloaded from a share link (for example Nextcloud, SharePoint, Google
Drive, Dropbox), a web address or an FTP server. Split archives (name.zip.001, .002, …, as 7-Zip splits files) are joined first.
Encrypted backups ask for their password.

Database and files of the backup replace those of this site. The site keeps its address, its
wp-config.php and the configuration of its server; addresses and paths of the backed-up site are
rewritten. What the backup carries of a connection to Lighthouse is removed.

While the dump is imported, plugins, options and users of the site are replaced. The work runs
through the file step.php of the plugin, which loads only the base of WordPress and is opened
with a token of the running restore. Servers that block direct access to PHP files of plugins
cannot run the restore.

This plugin was developed with the help of AI.

== Changelog ==

= 1.0.1 =
* Deleting the plugin removes the working folder of a restore that was not finished, with the backup uploaded into it.

= 1.0.0 =
* First stable version; no functional changes compared to 0.4.0.

= 0.4.0 =
* Share links of SharePoint and OneDrive for work or school, Box and Seafile are downloaded directly, besides those of Nextcloud, ownCloud, Google Drive and Dropbox.
* A backup can be downloaded from an FTP server (ftp:// or ftps://, with TLS where the server offers it); user name and password are discarded once the download is complete.
* Links of a personal OneDrive are refused with a clear message, as they do not deliver the file itself.

= 0.3.0 =
* The plugin is named WP Lighthouse Restore and is found under Tools → WP Lighthouse Restore.
* Backups with the file names database.zip, files.zip and database.sql are restored, and still those with the earlier names.

= 0.2.0 =
* License raised to GPL-3.0-or-later; the license text is part of the plugin.
* Code formatted to the WordPress coding standards; no change in behaviour.

= 0.1.0 =
* First version.
