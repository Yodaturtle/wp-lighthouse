=== WP Lighthouse Connector ===
Tags: management, updates, remote
Requires at least: 6.2
Tested up to: 7.2
Requires PHP: 7.3
Stable tag: 1.9.0
License: GPLv3 or later
License URI: https://www.gnu.org/licenses/gpl-3.0.html

Connects a WordPress site with a self-hosted Lighthouse instance for central management of updates, plugins and inventory.

== Description ==

The connector accepts only commands signed by the paired Lighthouse instance. Lighthouse sets what it may do on the site when pairing and afterwards. Under Settings → WP Lighthouse this can be restricted to the site with “Changeable only here”.

* Pairing through a one-time pairing package with fingerprint
* Inventory: WordPress, PHP, plugins, themes, pending updates
* Installation and updates with signature check, self-check and automatic rollback
* Backend sign-in from Lighthouse with the user's own WordPress account (one-time token); the technical user works only in commands and has neither password sign-in nor browser session
* Queue: changing commands are confirmed at once, carried out by the site and their result reported afterwards
* Protection against deactivation and deletion, unlocked with a code from Lighthouse
* Complete remote removal
* Manage pages, posts, comments, media, users and the WordPress settings from Lighthouse
* Protective switches against common attack surfaces, each switchable on its own
* Security headers (HSTS, X-Content-Type-Options, X-Frame-Options, Referrer-Policy, Permissions-Policy) through a block of its own in the .htaccess or through PHP, checked after every change
* Several Lighthouse instances on one site: per instance its own key, modules, technical user and log
* Settings lockable in WordPress, so that only the primary instance changes them
* Local log of all received commands
* Emergency unlock through the constant LIGHTHOUSE_CONNECTOR_UNLOCK in wp-config.php
* Emergency stop through the constant LIGHTHOUSE_CONNECTOR_DISABLED in wp-config.php
* For development and tests only: the constant LIGHTHOUSE_CONNECTOR_ALLOW_INSECURE in wp-config.php permits a Lighthouse address without HTTPS
* English and German interface

The plugin sends data only to the Lighthouse instance it was paired with. It changes WordPress settings only on instruction from Lighthouse and uses neither application passwords nor XML-RPC. Multisite is not supported.

This plugin was developed with the help of AI.

== Changelog ==

= 1.9.0 =
* Comments from Lighthouse with the module “Content”: list with search, approve, reject, spam, trash, delete, empty spam and trash, edit and answer in the name of a user of the site. No e-mails are sent. The inventory names the number of comments by status and how many entries accept new ones.
* Several capabilities can be removed from all roles at once.

= 1.8.1 =
* Restore: without “exact”, the result names how many files of the site are not in the backup and stayed.
* Temporary files of the connector that a broken-off request left behind are removed: by an exact restore, when their folder is listed and with the heartbeat. Backups leave them out, a restore never writes them.
* The test file of the security check and the check file of a staging copy also go when the request ends with an error.
* Staging copy: its REST API answers signed-in users only, XML-RPC is off (applies to copies built from now on).
* Activating, deactivating and deleting a plugin always need the module “Plugins”.

= 1.8.0 =
* What an instance may do on the site is now called “modules” in all texts: the card “Modules of this instance”, the activity log, the privacy report and the messages. Capabilities of WordPress roles keep their name.

= 1.7.0 =
* Transfer a staging copy back to the site: its files (plugins, themes, must-use plugins, uploads, languages), or its files and its database. Files changed on the site since the copy was built stay; the tables of the copy take the place of those of the site in one switch, the settings of the connector stay those of the site.

= 1.6.0 =
* Further security facts: drop-ins in wp-content with file name, size and date; accounts that may write content and have not signed in for 180 days (sign-ins are noted from this version on, as user meta “lhc_last_login”); pingbacks open for new posts.
* Protective switch “Switch off pingbacks and trackbacks”.
* Custom menu links without an address, as entries that cannot be clicked.

= 1.5.0 =
* Activity log with the new capability “activity”: sign-ins, content, media, comment moderation, menus, users and roles, settings, plugins, themes, the file editor, exports and imports, each with the account that acted. Lighthouse fetches the entries; on the site they stay for an adjustable period (30 days by default). Changed texts are kept as a comparison on the site and shown in Lighthouse only on request with the capability “content”.

= 1.4.0 =
* The inventory names the makers and the purpose of plugins and themes, the must-use plugins, the drop-ins and the settings of WordPress that matter for a privacy statement (counts only, no persons), for the privacy report of the whole site in Lighthouse.

= 1.3.0 =
* Themes from the Lighthouse repository show their updates in the theme updates of WordPress and can be updated there.

= 1.2.0 =
* Incremental backups: the files are listed first and only the ones Lighthouse asks for are sent; tables that did not change are left out.

= 1.1.1 =
* Explanations for the switches X-Content-Type-Options, Referrer-Policy and the user list of the REST API.

= 1.1.0 =
* New protective switch “Switch off the AI functions of WordPress” (WordPress 7.0 and later): no AI providers and no AI requests; stored API keys stay.
* The security check reports AI providers of WordPress that have credentials.

= 1.0.0 =
* First stable version; no functional changes compared to 0.52.2.

= 0.52.2 =
* The role editor groups capabilities by the plugins installed on the site, recognised by their folder name, instead of a fixed list of plugins.

= 0.52.1 =
* The rating choices for avatars are translated completely.

= 0.52.0 =
* The plugin is named WP Lighthouse Connector; its settings are under Settings → WP Lighthouse. Slug, folder and stored data are unchanged.
* Restore reads backups whose dump is named database.sql, and still those with the earlier name.
* The instructions of a backup in the WordPress folder are kept under their English name as well.

= 0.51.0 =
* Rejected requests are no longer counted per address. Behind a reverse proxy or a CDN all visitors share one address, so the former lock after 30 rejected requests could shut out Lighthouse itself. Signatures and one-time tokens cannot be guessed; the lock added no protection.
* The privacy report no longer lists a counter of rejected requests.

= 0.50.0 =
* License raised to GPL-3.0-or-later; license texts are part of the plugin.
* Thirteen messages that stayed English are translated.
* The description of the staging guard and the label of the core capability group for additional CSS are translatable English texts.
* Code formatted to the WordPress coding standards; no change in behaviour.

= 0.49.0 =
* Updates that other plugins hide from WordPress are found: the stored update data is compared with what remains after the filters, and the report names what is missing and which plugins hook in. An update a plugin hides for itself is left out.
* The update check of the connector is no longer stopped by code that pretends a fresh check when the data is read.

= 0.48.0 =
* Restore: "exact" removes the files and tables of the site that the backup does not hold, so that nothing added after the backup survives (Lighthouse offers it only with a backup of the present state first). Configuration, the connector, drop-ins, caches and a staging copy stay.
* Restore as a test copy: search engines are asked to stay away and the site sends no e-mails at all.
* New switch "Send no e-mails at all", also for plugins that send through WordPress.
* Archives of Lighthouse 0.64 carry lighthouse-backup.json; it is not written into the site.

= 0.47.1 =
* Security: the site reports who uses its REST API – every plugin, theme and WordPress itself with its namespaces, routes and routes open to visitors. With "REST API only for signed-in users" on, single namespaces can stay open to visitors ("Open to visitors nevertheless"), on the settings page and from Lighthouse.

= 0.47.0 =
* Restore: with the new right "Restore", Lighthouse can play a backup of another site onto this one. The archives arrive in pieces, then files and database are replaced step by step while visitors see a maintenance page. The connection of this site to Lighthouse, its technical users, its address, wp-config.php, .htaccess and drop-ins stay; what the backup carries of another connection is removed, and addresses and paths of the backed-up site are rewritten.

= 0.46.3 =
* Backups: the site also names its technical users, so the instructions for restoring a copy elsewhere can tell which account to remove.

= 0.46.2 =
* Backups: the site reports its versions, table prefix, charset, addresses and folder, and the SQL dump names them in its header, so a backup can be restored by hand.

= 0.46.1 =
* Staging: a copy that is not finished answers with 503 instead of offering the WordPress installer.
* Staging: works with a wp-config.php that sets the table prefix with an expression, as container images do.

= 0.46.0 =
* Menus: classic menus with the locations of the theme and the navigations of block themes can be read, created, changed and deleted, with entries moved, nested and removed. Blocks of a navigation that are no links stay as they are; a menu changed on the site in the meantime is not overwritten.
* Settings can be listed without their values and read for one plugin at a time.
* Comments, search and the REST API for visitors are switched under “Security”; “Functions” keeps the functions of the backend and the e-mails.

= 0.45.0 =
* New right “backup”, off unless granted: the site hands its database (as SQL) and the files of the WordPress folder to Lighthouse, in small parts built one after the other. Every part is removed as soon as Lighthouse has fetched it, so the site never holds more than one; a backup nobody continues is cleared after six hours.
* Tables are read in portions by their key, binary content is written as hexadecimal digits, views and triggers follow without the account that defined them. Links, cache folders and files that cannot be read are left out and counted.

= 0.44.0 =
* New right “files”, off unless granted: an instance that holds it lists the WordPress folder, reads and writes files in pieces, deletes files and folders and creates folders. Everything stays inside the WordPress folder; steps upwards and links that lead out of it are refused. The files of the connector itself cannot be changed or deleted this way.
* A file takes its place only when all pieces arrived and size and hash fit; pieces of an upload that was not finished are removed after an hour.
* Reading or writing a file is noted once in the log, not once per piece.
* Site Health: sentences of neighbouring paragraphs no longer run together.

= 0.43.0 =
* The folder of an installed plugin or theme can be handed to Lighthouse as an archive, in pieces (right “Plugins”). The archive lies in the temporary folder under a random name and is removed after the transfer, at the latest after an hour.
* The checks of Site Health run in the background once a day; their results (check, result, area, description) are part of the report to Lighthouse. Nothing personal is kept.

= 0.42.0 =
* Changes made on the site itself are noted and reported to Lighthouse: plugins and themes installed, activated, deactivated, updated or deleted, updates of WordPress, administrators added or removed. What a command of Lighthouse does is not noted. Who made a change is named only to an instance with the right “Users”.
* New switch “Report stopped e-mails to Lighthouse”: subject and text of the e-mails of WordPress that are switched off appear as notifications in Lighthouse instead of being dropped.
* The notes are kept as long as the log of commands and are named in the privacy report.

= 0.41.0 =
* A connector handed out by Lighthouse with a pairing package can bring the settings of the connector of another site as presets: protection, functions, e-mails, security headers, display and retention. They pass the same checks as settings sent by Lighthouse.
* Staging copy on real databases: tables with foreign keys point to the tables of the copy, tables with a key of several columns are read in the order of that key, computed columns are left to the database, views and triggers are counted and named in the result.
* Staging copy: big files are copied in parts over several steps, the free space is checked before every file.
* Staging copy: the address of the site is also rewritten where it is URL-encoded, stands without a scheme or with or without “www.”.

= 0.40.0 =
* New tab “Functions”: switches that replace the usual small add-on plugins. Switch off comments, switch off the search of the site, REST API only for signed-in users, hide Site Health, hide update notices in the backend. All are off at first; nothing is deleted.
* E-mails of WordPress can be switched off one by one: about automatic updates, to the administrator about new users and about reset passwords, about new comments. E-mails of other plugins are not touched.
* The connector can be handed out by Lighthouse with a pairing package inside. Activated, it pairs the site by itself, takes over the chosen rights and removes the package.
* Settings interface 2.5: an action can take a file and hand one out, for importing and exporting the settings of a plugin. Data formats only, up to 2 MB.
* The inventory carries the page of a plugin from its header, so Lighthouse can link it for plugins that are not from WordPress.org.

= 0.39.0 =
* Installing from WordPress.org can name the version to install instead of the current one. Lighthouse 0.54 or later uses this for plugins a bundle holds at one version.

= 0.38.0 =
* Faster page views: the connector reads its state with the options WordPress loads anyway and no longer runs database queries of its own on a page view; its classes are loaded only when they are needed.
* Page head in the uniform structure: symbol, name, state and version, the save actions of the tab in view and the display mode. Head and tab bar stay in view while the page scrolls.
* Removing the connector from Lighthouse now deletes the same data as deleting the plugin, including the settings of the security headers, of embedding and of trusted proxies and the files the connector wrote.

= 0.37.0 =
* Privacy report in the uniform structure “privacy-report/1”: header, scope, categories under their types with fixed terms for origin, storage, retention, erasure and disclosure, flags and notices. The tab, the Markdown export and Lighthouse use the same structure.
* Settings interface 2.4: a plugin hands out its structured privacy report through the entry “privacy” of its provider. The connector passes the reports of all plugins on with a command of its own (right “Plugin settings”). Lighthouse 0.52 or later; older versions keep getting the report as a tab.
* Settings interface 2.4: hints at a field. A field may carry “notice” (a note or warning about the stored value), a colour field “contrast” (the other colour it has to stand out from and the minimum ratio), which Lighthouse checks while the colour is changed.

= 0.36.0 =
* Security headers: Strict-Transport-Security, X-Content-Type-Options, X-Frame-Options, Referrer-Policy and Permissions-Policy, each with a switch of its own and values from fixed lists. Method automatic, .htaccess or PHP: automatic writes a block “WP Lighthouse” into the .htaccess and falls back to PHP when the headers do not arrive. Before writing, the .htaccess is backed up; if the front page then fails or cannot be reached, the backup goes back at once. Headers that already arrive from in front of the site are not added; headers set elsewhere in the .htaccess are not written twice. Uninstalling removes the block.

= 0.35.0 =
* Session poll: while somebody works on the site in Lighthouse, a scheduled run of polling mode keeps asking with requests that wait there for work, so commands run at once instead of with the next minute. Lighthouse 0.50 or later.

= 0.34.0 =
* Checks from inside what a look from outside could only ask for like an attacker: a debug log in the web directory and the listing of the uploads (asked by the site itself once in six hours). Lighthouse no longer requests such addresses, so protection systems of hosting providers no longer block it.
* Polling mode: a visit to the backend asks for work as well, at most once a minute, after the page went out; the connection card shows the address for a cron job of the hosting provider.
* The recovery key also arrives with the answer to a poll.
* Notices keep the colours of the page in dark mode.

= 0.33.0 =
* Recovery key: Lighthouse creates one per site and keeps it; the site stores only its hash. Entered under Settings → WP Lighthouse → Access, it lifts the settings lock and the protection against deactivation when the primary instance cannot be reached. Five wrong entries pause the entry for 15 minutes; every use is logged and reported to Lighthouse.
* Neutral greys as in Lighthouse.
* Disabled selection fields show a single arrow.

= 0.32.2 =
* The settings page takes the whole content area next to the menu, in light and dark mode; in dark mode a thin line separates it from the menu.
* Standard neutral greys for light and dark mode.
* Tab and button bars adapt to the width without a scrollbar: what does not fit moves into "More" or "…"; with very little room the bar shows the active tab and "…".

= 0.32.1 =
* The user list for Lighthouse can be filtered by several roles at once.

= 0.32.0 =
* New right per connection: sign in to the backend as the Lighthouse user. With it, opening the backend from Lighthouse signs in as the technical user of the connection, without an own account on the site. Off by default and only together with the backend sign-in. Password sign-in, application passwords and password reset of the technical user stay blocked; a session lasts at most 8 hours and ends at once when the right is taken away. Both sides log who signed in.
* New settings page: head with version, state and the display mode (automatic, light, dark, kept per user), tabs Access, Security, Display, Retention and GDPR, settings in cards with switches, saving without reloading, the save actions on top. The roles of the user overview are chosen through a search field. The log is loaded when its tab opens, page by page, and can be searched and sorted.
* The settings of the connector in Lighthouse are grouped in the same tabs.
* Fixed: files linked in content by their address only were not recognised.

= 0.31.0 =
* Roles and capabilities: Lighthouse reads the roles with a grouped catalogue of all capabilities and creates, copies, renames, changes and deletes roles; own capabilities can be created and removed. Falls under the right to manage users. The role “Administrator” keeps all of its capabilities and cannot be deleted, nor can the default role for new users.
* Settings interface 2.3: field type “action” – a button that runs a callback of the plugin without saving and reports its result.

= 0.30.0 =
* Installs and updates themes from the own repository of Lighthouse, checked by a signature of their own. An active theme is backed up before its update; the previous version comes back if the site stops answering.
* The inventory tells which themes the instance delivered.
* WordPress no longer offers a theme of the same name from WordPress.org in place of a theme delivered by Lighthouse.

= 0.29.0 =
* Themes can be managed from Lighthouse: install from WordPress.org, activate and delete. This falls under the right for plugins. The active theme and its parent cannot be deleted.
* After a plugin was switched on or off, the commands that follow run in a fresh request. A plugin that takes the place of another one can therefore be activated safely, even when both define the same functions.
* In polling mode, the answer to a command that ended with a PHP error is delivered by the next run, which also takes the command that follows.

= 0.28.0 =
* The log can be kept for good instead of for a number of days.
* The result of an installation says what happened: “Updated from 1.0 to 1.1”, “Version 1.1 installed again” or “Version 1.1 installed”.

= 0.27.0 =
* The inventory tells for every plugin when its files were last written. Lighthouse uses it to show since when the installed version is in place.

= 0.26.0 =
* Privacy report: a tab “GDPR” in the settings lists the kinds of data the connector stores, logs and passes on, with retention, erasure, access and disclosure, and exports it as Markdown. The same report is available in Lighthouse.
* Retention of the log: the log of commands and the notes about embedded sessions are kept for a period that can be set (90 days by default) and are cleaned up automatically.
* The states of a connection on its tab follow the language of the site.
* Removing the connector deletes everything it stored, including keys and technical users. This is on purpose: a technical user must not stay behind without the connector that guards it.

= 0.25.0 =
* Translatable: English source texts with the text domain lighthouse-connector; German translation included (de_DE, de_DE_formal, de_AT, de_CH). Messages to Lighthouse follow the language of the site.
* The file written for the visitor address before all other plugins carries an English description.
* The report names every language pack WordPress.org offers (with language and date), so Lighthouse can show which translation update is pending.
* Updating translations names a pack that WordPress.org offers again right after delivering it, instead of counting it as pending forever.
* No translation is loaded before WordPress is ready (protective switches read only their names while loading).

= 0.24.0 =
* Shared security notes: decisions on findings, exceptions and the outside check of every connected instance are kept on the site; each instance writes only its own entry and sees those of the others in the report.
* Fixed identifier of the site in the report, so an instance recognises a site it reaches in two ways.

= 0.23.0 =
* User overview: roles whose accounts Lighthouse shows in its user overview (site setting, also from Lighthouse).
* Backend sign-in from Lighthouse only with the user's own WordPress account (same email address); without a matching account the sign-in page opens. The technical user no longer has a browser session; existing sessions end with the update.
* Settings page: tabs switch without reloading; separate “Security” tab with protective switches, trusted proxies and the protection against deactivation.

= 0.22.0 =
* Trusted proxies: behind a reverse proxy, the visitor address from X-Forwarded-For applies, only for requests from the listed proxies and before all other plugins (must-use file); filter lighthouse_trusted_proxies; note about a proxy without an entry.

= 0.21.0 =
* Settings interface 2.2: field type “rows”, choices with hint, tag, grouping and state, choices loaded on demand (command settings.options) with a describe function, version in the filter and as a constant.

= 0.20.0 =
* Settings interface: display fields (info, readonly) no longer count as a change made in the meantime.

= 0.19.0 =
* Sign-in in the frame without needless deletion cookies: smaller answer, no 502 behind proxies with a small buffer.
* Size of the answer and the further allowed addresses for diagnosing the embedding.

= 0.18.0 =
* Backend sign-in with the user's own WordPress account when Lighthouse names a matching email address.
* Embedding also for a Lighthouse instance that includes the site through its paired instance.

= 0.17.0 =
* Staging copies: copy of the site in a subfolder or in an empty folder with its own address, with its own table prefix; visible only to signed-in users, without emails, schedules and pairing. New permission “Create and delete staging copies”.

= 0.16.0 =
* Remembers the plugin pages in the menu when the backend opens; Lighthouse can open exactly these pages right after sign-in.

= 0.15.0 =
* Reports the state of common backup plugins (UpdraftPlus, BackWPup, WPvivid, All-in-One WP Migration, Duplicator): last backup, destination, schedule.

= 0.14.0 =
* Uploads folder: every PHP file is judged by its content (running code or commands, obfuscated code, request parameters together with file access) and assigned to the plugin or theme whose folder it lies in.
* The connector checks with a short-lived test file whether the web server runs PHP in the uploads folder.
* New protective switch “Block PHP in the uploads folder” (.htaccess for Apache and LiteSpeed); removing the connector lifts the block again.
* Files with a fixed status answer and pure data files no longer count as program files.
* Labels: “Manage further Lighthouse instances of this site”; “capabilities” are now called “permissions”.

= 0.13.1 =
* When a connection ends on the site – disconnected in WordPress, removed by the primary instance or because the connector is removed – the site signs off at the Lighthouse instance concerned, which then shows “Disconnected on the site” instead of an unreachable site.

= 0.13.0 =
* A site can be connected with several Lighthouse instances. Each connection has its own key, permissions, technical user and log. A command acts only in the connection of the instance that signed it; no instance reads or changes anything of another.
* The first instance is the primary instance. Only it updates and protects the connector, reaches protective switches and display settings, and can require that it approves further instances. It sees name, address and permissions of the others; the others only learn that they are not alone.
* A plugin from a Lighthouse repository stays with the instance that delivered it. Another instance can trigger the update; the site fetches the package from the owner. A foreign package for the same plugin is rejected.
* “Remove connector” from a further instance removes only its connection.
* Settings page rebuilt: one tab per instance, one for connecting, one for the site (protective switches, management, display).
* Settings lockable: the page in WordPress then only displays them; changes are made in the primary instance. Without a connected primary instance the lock does not apply.
* An existing pairing continues unchanged and is the primary instance.

= 0.12.0 =
* Lighthouse sets what it may do on the site: when pairing and afterwards from the view of the site. With “Changeable only here” the decision stays on the site.
* The WordPress settings (General, Writing, Reading, Discussion, Media, Permalinks, Privacy) can be read and changed from Lighthouse. The addresses of the site are only displayed.
* New capability “Embed the backend in Lighthouse (beta)”: Lighthouse shows backend and site preview in its own window. Only the paired instance may embed the site; the session applies only there. Requires HTTPS.
* Content: pages in their structure, the media of a site, and for every file where it is used (featured image, content, fields of page builders, logo and site icon).
* Runs from PHP 7.3.
* File check: the comparison of the WordPress files considers the language edition; a file counts as unchanged if it matches the English or the translated edition. PHP files in the uploads folder that contain only comments or the usual exit line are no longer reported. Reported files come with size and modification date.

= 0.11.0 =
* Settings interface version 2.0 (own version number, independent of the connector): plugins appear in Lighthouse under their name from WordPress; tabs, sections with description, further field types (email, address, colour, date, time, list, code, choice as radio buttons, hint), details such as unit, limits, required field and dependent fields. Existing descriptions keep working unchanged.
* The interface answers only inside a checked, signed command of the paired Lighthouse instance. Calls from elsewhere are rejected.
* Two further reports for the security findings: sensitive files in the web folder (database dumps, .git, .env, diagnostic scripts; names only) and error output in the browser according to the PHP configuration.

= 0.10.0 =
* Reports from inside what Lighthouse previously had to query from outside: copy of wp-config.php in the web folder, author query, user list of the REST API (taking the protective switches into account). Lighthouse thus needs no requests that hosting protection systems treat as attacks.

= 0.9.0 =
* Protective switches: lock the file editor in the backend, switch off XML-RPC, user list of the REST API only for signed-in users, do not reveal user names through ?author=, switch off application passwords. All start switched off and can be switched under Settings → WP Lighthouse or from Lighthouse.

= 0.8.0 =
* File check: once a day with the regular report and on request from Lighthouse. WordPress core files are compared with the official checksums; reported are changed core files, foreign program files in the WordPress folders and program files in the uploads folder. Only file names are sent, nothing is changed.
* Further reports for the security findings in Lighthouse: debug log in the default path, file permissions of wp-config.php, automatic updates, default role of new accounts, number of administrators.

= 0.7.0 =
* Standard management from Lighthouse: pages and posts, media library, users. The actions run through the WordPress REST interface as the technical user.
* Two separately grantable capabilities for this: “Manage pages, posts and media” and “Create, change and delete users”.
* Emails go out only if the command explicitly asks for it. The technical user and the last administrator are protected against changes from Lighthouse.
* The backend sign-in can open a specific view directly (fixed list, everything else ends on the dashboard).

= 0.6.0 =
* Queue on the site: installing, updating, activating, deactivating and deleting are confirmed at once and carried out afterwards. The result goes to Lighthouse even if the original connection broke; undelivered results follow with the next contact.
* After a self-update the queue continues in a new request with the new code.
* Protection against deactivation and deletion, switchable from Lighthouse. Unlock for 15 minutes with a one-time code signed by Lighthouse under Settings → WP Lighthouse.
* Complete removal on instruction from Lighthouse: technical user, options, schedules, cache, then deactivation and deletion; leftovers are reported.
* The capabilities of the site are checked again before every command from the queue.

= 0.5.0 =
* Polling mode: sites that Lighthouse cannot reach fetch their commands themselves (WP-Cron, every minute). Answers that could not be delivered go out with the next poll.
* Backend sign-in in polling mode through a one-time sign-in ticket signed by Lighthouse.
* Updates of plugins from the Lighthouse repository appear in the plugin list and can be installed there; the package is checked on update (size, checksum, signature). Can be switched off.
* Clearer error message when the address of the site does not match the pairing.

= 0.4.0 =
* Menu entry under “Settings” can be switched off; the page stays reachable from the plugin list.
* Display settings and the recipient of the technical user's content can also be changed from Lighthouse. What Lighthouse may do on the site stays a purely local setting.

= 0.3.0 =
* Settings of prepared plugins can be changed from Lighthouse (filter lighthouse_connector_settings).

= 0.2.0 =
* Updates for WordPress, themes and translations.
* Security status in the inventory.

= 0.1.0 =
* First version: pairing, inventory, plugin management, updates with rollback, backend sign-in, reports to Lighthouse.
