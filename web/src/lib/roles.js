import { tr } from './i18n.js';
// Names of capabilities and their groups in the role editor. Core capabilities have names
// of their own; all others are shown as their technical name in words.

export const CORE_CAP_LABELS = {
  edit_dashboard: tr('role_caps.edit_dashboard'),
  edit_files: tr('role_caps.edit_files'),
  export: tr('role_caps.export'),
  import: tr('role_caps.import'),
  manage_links: tr('role_caps.manage_links'),
  manage_options: tr('role_caps.manage_options'),
  moderate_comments: tr('role_caps.moderate_comments'),
  read: tr('role_caps.read'),
  unfiltered_html: tr('role_caps.unfiltered_html'),
  unfiltered_upload: tr('role_caps.unfiltered_upload'),
  update_core: tr('role_caps.update_core'),
  install_languages: tr('role_caps.install_languages'),
  update_languages: tr('role_caps.update_languages'),
  view_site_health_checks: tr('role_caps.view_site_health_checks'),
  delete_themes: tr('role_caps.delete_themes'),
  edit_theme_options: tr('role_caps.edit_theme_options'),
  edit_themes: tr('role_caps.edit_themes'),
  install_themes: tr('role_caps.install_themes'),
  switch_themes: tr('role_caps.switch_themes'),
  update_themes: tr('role_caps.update_themes'),
  resume_themes: tr('role_caps.resume_themes'),
  delete_others_posts: tr('role_caps.delete_others_posts'),
  delete_posts: tr('role_caps.delete_posts'),
  delete_private_posts: tr('role_caps.delete_private_posts'),
  delete_published_posts: tr('role_caps.delete_published_posts'),
  edit_others_posts: tr('role_caps.edit_others_posts'),
  edit_posts: tr('role_caps.edit_posts'),
  edit_private_posts: tr('role_caps.edit_private_posts'),
  edit_published_posts: tr('role_caps.edit_published_posts'),
  manage_categories: tr('role_caps.manage_categories'),
  publish_posts: tr('role_caps.publish_posts'),
  read_private_posts: tr('role_caps.read_private_posts'),
  upload_files: tr('role_caps.upload_files'),
  delete_others_pages: tr('role_caps.delete_others_pages'),
  delete_pages: tr('role_caps.delete_pages'),
  delete_private_pages: tr('role_caps.delete_private_pages'),
  delete_published_pages: tr('role_caps.delete_published_pages'),
  edit_others_pages: tr('role_caps.edit_others_pages'),
  edit_pages: tr('role_caps.edit_pages'),
  edit_private_pages: tr('role_caps.edit_private_pages'),
  edit_published_pages: tr('role_caps.edit_published_pages'),
  publish_pages: tr('role_caps.publish_pages'),
  read_private_pages: tr('role_caps.read_private_pages'),
  activate_plugins: tr('role_caps.activate_plugins'),
  delete_plugins: tr('role_caps.delete_plugins'),
  edit_plugins: tr('role_caps.edit_plugins'),
  install_plugins: tr('role_caps.install_plugins'),
  update_plugins: tr('role_caps.update_plugins'),
  resume_plugins: tr('role_caps.resume_plugins'),
  create_users: tr('role_caps.create_users'),
  delete_users: tr('role_caps.delete_users'),
  edit_users: tr('role_caps.edit_users'),
  list_users: tr('role_caps.list_users'),
  promote_users: tr('role_caps.promote_users'),
  remove_users: tr('role_caps.remove_users')
};

const GROUP_LABELS = {
  all: tr('role_groups.all'),
  core: tr('role_groups.core'),
  'core.general': tr('role_groups.core_general'),
  'core.themes': tr('role_groups.core_themes'),
  'core.posts': tr('role_groups.core_posts'),
  'core.pages': tr('role_groups.core_pages'),
  'core.plugins': tr('role_groups.core_plugins'),
  'core.users': tr('role_groups.core_users'),
  'core.deprecated': tr('role_groups.core_deprecated'),
  types: tr('role_groups.types'),
  custom: tr('role_groups.custom'),
  'custom.other': tr('role_groups.custom_other')
};

/** Name of a group: the own name for groups of the core, otherwise the one the site sends. */
export const groupLabel = (g) => GROUP_LABELS[g.key] || g.label || g.key;

/** A capability in words: the own name for the core, otherwise its name with spaces. */
export function capLabel(cap) {
  if (CORE_CAP_LABELS[cap]) return CORE_CAP_LABELS[cap];
  const level = /^level_(\d+)$/.exec(cap);
  if (level) return tr('role_caps.level', { n: level[1] });
  const words = cap.replace(/[_-]+/g, ' ').trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}
