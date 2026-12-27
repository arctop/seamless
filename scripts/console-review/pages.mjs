// pages.mjs -- the sweep's job list: the pages a console review captures, the
// instance each one is on, and the three modes every page is captured in.
// sweep.mjs turns it into shot.mjs jobs. Add a screen here when the console
// gains one.
//
// A page is { name, on, url } plus, where needed:
//   find     how to fill the {id} or {day} in the url on a freshly seeded
//            instance, whose ids and dates differ on every run:
//              { list: '/console/tasks' }   the first item the list page links to
//              { seed: /.../ }              the first capture of the pattern in the
//                                           instance's seed summary (seed-<letter>.txt)
//   expect   the document's HTTP status when it is not 200
//   noauth   open it signed out
import path from 'node:path';

// Instance A is the owner's scale with every screen and feature on, D the
// Diary fixture, B the small one at the defaults (Basic, features off), E the
// empty first run (instances.mjs).
export const PAGES = [
  { name: 'home', on: 'A', url: '/console/' },
  { name: 'now', on: 'A', url: '/console/now' },
  { name: 'interactions', on: 'A', url: '/console/interactions' },
  { name: 'mishaps', on: 'A', url: '/console/mishaps' },
  { name: 'diary', on: 'A', url: '/console/diary' },
  { name: 'projects', on: 'A', url: '/console/projects' },
  { name: 'project-ops', on: 'A', url: '/console/projects/example-ops' },
  { name: 'project-orbital', on: 'A', url: '/console/projects/orbital' },
  { name: 'plans', on: 'A', url: '/console/plans' },
  { name: 'plans-shipped', on: 'A', url: '/console/plans?lens=shipped&w=all' },
  { name: 'plan-billing', on: 'A', url: '/console/plans/billing-webhooks-v2' },
  { name: 'plan-awaiting', on: 'A', url: '/console/plans/api-rate-limiting' },
  { name: 'tasks', on: 'A', url: '/console/tasks' },
  { name: 'task', on: 'A', url: '/console/tasks/{id}', find: { list: '/console/tasks' } },
  { name: 'sessions', on: 'A', url: '/console/sessions' },
  { name: 'sessions-expired', on: 'A', url: '/console/sessions?status=expired&w=all' },
  { name: 'session', on: 'A', url: '/console/sessions/{id}', find: { list: '/console/sessions' } },
  { name: 'session-ended', on: 'A', url: '/console/sessions/{id}', find: { list: '/console/sessions?status=completed' } },
  { name: 'session-mishap', on: 'A', url: '/console/sessions/{id}', find: { list: '/console/mishaps?tab=reports' } },
  { name: 'locks', on: 'A', url: '/console/locks' },
  { name: 'board', on: 'A', url: '/console/board' },
  // The addresses of screens that are Settings sections now (families,
  // privacy, system), part of Labs (trials) or a list in Privacy (context)
  // stay in the sweep: each must still open its page.
  { name: 'families', on: 'A', url: '/console/families' },
  { name: 'access', on: 'A', url: '/console/access' },
  { name: 'library', on: 'A', url: '/console/library' },
  { name: 'library-memories', on: 'A', url: '/console/library?type=memories' },
  { name: 'library-notes', on: 'A', url: '/console/library?type=notes' },
  { name: 'project-memories', on: 'A', url: '/console/projects/example-ops?tab=memories' },
  // The two addresses the Library took in lead to it.
  { name: 'memories', on: 'A', url: '/console/memories' },
  { name: 'memories-project', on: 'A', url: '/console/memories?project=example-ops' },
  // The scale seed names one memory page and one note page to measure.
  { name: 'memory', on: 'A', url: '/console/memories/{id}', find: { seed: /^\s*memory page\s+\/console\/memories\/([0-9A-Z]{26})\s*$/m } },
  { name: 'notes', on: 'A', url: '/console/notes' },
  { name: 'note', on: 'A', url: '/console/notes/{id}', find: { seed: /^\s*note page\s+\/console\/notes\/([0-9A-Z]{26})\s*$/m } },
  { name: 'sky', on: 'A', url: '/console/sky' },
  { name: 'retrieval', on: 'A', url: '/console/gardener?charts=1' },
  { name: 'gardener', on: 'A', url: '/console/gardener' },
  { name: 'held', on: 'A', url: '/console/held' },
  { name: 'labs', on: 'A', url: '/console/labs' },
  { name: 'trials', on: 'A', url: '/console/trials' },
  { name: 'system', on: 'A', url: '/console/system' },
  { name: 'privacy', on: 'A', url: '/console/privacy' },
  { name: 'settings', on: 'A', url: '/console/settings' },
  { name: 'settings-features', on: 'A', url: '/console/settings?s=features' },
  { name: 'settings-setup', on: 'A', url: '/console/settings?s=setup' },
  { name: 'settings-updates', on: 'A', url: '/console/settings?s=updates' },
  { name: 'settings-backups', on: 'A', url: '/console/settings?s=backups' },
  { name: 'settings-gardener', on: 'A', url: '/console/settings?s=gardener' },
  { name: 'settings-locked', on: 'A', url: '/console/settings?s=locked' },
  { name: 'settings-system', on: 'A', url: '/console/settings?s=system' },
  { name: 'settings-privacy', on: 'A', url: '/console/settings?s=privacy' },
  { name: 'settings-families', on: 'A', url: '/console/settings?s=families' },
  { name: 'settings-briefing', on: 'A', url: '/console/settings?s=briefing' },
  { name: 'settings-workspaces', on: 'A', url: '/console/settings?s=workspaces' },
  { name: 'settings-engine', on: 'A', url: '/console/settings?s=engine' },
  { name: 'search', on: 'A', url: '/console/search?q=deploy' },
  { name: 'context', on: 'A', url: '/console/context' },
  { name: 'notfound', on: 'A', url: '/console/no-such-screen', expect: 404 },
  // With the sign-in cookie the login page answers with a redirect to Home.
  { name: 'login', on: 'A', url: '/console/login', noauth: true },
  // The Diary seed lays its fullest day, the one with seven agents, a few
  // weekdays back, and names it in its summary.
  { name: 'diary-fixture', on: 'D', url: '/console/diary?day={day}', find: { seed: /^\s*\w{3} (\d{4}-\d{2}-\d{2})\s+\d+\s+seven-agents\b/m } },
  { name: 'diary-fixture-today', on: 'D', url: '/console/diary' },
  { name: 'b-home', on: 'B', url: '/console/' },
  { name: 'b-sky', on: 'B', url: '/console/sky' },
  { name: 'b-plans', on: 'B', url: '/console/plans' },
  { name: 'b-tasks', on: 'B', url: '/console/tasks' },
  { name: 'b-settings', on: 'B', url: '/console/settings' },
  { name: 'e-home', on: 'E', url: '/console/' },
  { name: 'e-sky', on: 'E', url: '/console/sky' },
  { name: 'e-plans', on: 'E', url: '/console/plans' },
  { name: 'e-memories', on: 'E', url: '/console/memories' },
];

// MODES are the three captures of every page, and the shot.mjs options of each.
export const MODES = {
  dark: { theme: 'dark' },
  light: { theme: 'light' },
  phone: { theme: 'dark', mobile: true },
};

const ULID = '[0-9A-HJKMNP-TV-Z]{26}';

// firstItem is the id of the first item a list page links to: the first
// /console/<kind>/<ULID> href in its HTML, where <kind> is the list's own
// last path part. Empty when the page links to none.
export function firstItem(listPath, html) {
  const kind = listPath.split('?')[0].replace(/\/+$/, '').split('/').pop();
  const m = new RegExp(`href="/console/${kind}/(${ULID})["?#]`).exec(html);
  return m ? m[1] : '';
}

// fill returns page.url with its {id} or {day} replaced by value.
export function fill(page, value) {
  return page.url.replace(/\{(id|day)\}/, value);
}

// jobFor is the shot.mjs job of one page in one mode: a viewport capture, a
// full-height capture, the metrics and the visible text, under dir/<mode>/.
export function jobFor(page, url, mode, dir, opts = {}) {
  const at = (suffix) => path.join(dir, mode, `${page.name}${suffix}`);
  return {
    name: page.name,
    on: page.on,
    url,
    ...MODES[mode],
    ...(page.noauth ? { noauth: true } : {}),
    ...(opts.fonts ? { fonts: opts.fonts } : {}),
    ...(opts.wait !== undefined ? { wait: opts.wait } : {}),
    out: at('.png'),
    full: at('-full.png'),
    metrics: at('.json'),
    text: at('.txt'),
  };
}
