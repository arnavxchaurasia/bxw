// Single source of truth for copy, links, and command data on the bxw site.
// Swap OWNER / REPO / SITE_URL here to point the page at another repository.

export const REPO = {
  owner: 'arnavxchaurasia',
  name: 'bxw',
  url: 'https://github.com/arnavxchaurasia/bxw',
  version: '0.1.0',
  license: 'MIT',
  year: '2026',
  author: 'Arnav Chaurasia',
};

export const LINKS = {
  repo: REPO.url,
  issues: `${REPO.url}/issues`,
  releases: `${REPO.url}/releases`,
  contributing: `${REPO.url}/blob/main/CONTRIBUTING.md`,
  coc: `${REPO.url}/blob/main/CODE_OF_CONDUCT.md`,
  changelog: `${REPO.url}/blob/main/CHANGELOG.md`,
  security: `${REPO.url}/blob/main/SECURITY.md`,
  readme: `${REPO.url}/blob/main/README.md`,
  licenseFile: `${REPO.url}/blob/main/LICENSE`,
  watchers: `${REPO.url}/watchers`,
  forks: `${REPO.url}/forks`,
  profile: `https://github.com/${REPO.owner}`,
  npm: 'https://www.npmjs.com/package/bxw',
};

/** Static fallbacks for live GitHub numbers. Replaced client-side when the API answers. */
export const GH_FALLBACK = {
  stars: 0,
  forks: 0,
  watchers: 0,
};

// ---------------------------------------------------------------------------
// Terminal transcript model
// ---------------------------------------------------------------------------

export type Kind =
  | 'cmd' // a command line (prompt-prefixed when the block's prompt is "ps"); copied
  | 'out' // plain stdout
  | 'dim' // muted stdout
  | 'ok' // success output
  | 'info'
  | 'warn'
  | 'err'
  | 'cmt' // shell comment (not copied)
  | 'blank'
  | 'raw'; // pre-highlighted HTML

export interface Line {
  k: Kind;
  v: string;
}

const cmd = (v: string): Line => ({ k: 'cmd', v });
const out = (v: string): Line => ({ k: 'out', v });
const dim = (v: string): Line => ({ k: 'dim', v });
const ok = (v: string): Line => ({ k: 'ok', v });
const cmt = (v: string): Line => ({ k: 'cmt', v });
const blank: Line = { k: 'blank', v: '' };
const raw = (v: string): Line => ({ k: 'raw', v });

export const HERO_LINES: Line[] = [
  cmd('bxw launch edge https://news.ycombinator.com'),
  dim('daemon up · edge · tab F0DBC61D'),
  blank,
  cmd('bxw list tabs edge'),
  raw('F0DBC61D  Default  "Hacker News"  https://news.ycombinator.com'),
  blank,
  cmd('bxw snapshot F0DBC61D --budget 400'),
  raw('   [e1] link    "Hacker News"'),
  raw('   [e2] link    "new"'),
  raw('   [e3] link    "past"'),
  raw('   [e7] link    "Show HN: bxw – drive your real browser from an AI agent"'),
  dim('   …'),
  blank,
  cmd('bxw click F0DBC61D e7'),
  ok('clicked e7 -> 14 nodes changed'),
];

export const DIFF_LINES = [
  { k: 'ctx', v: '  [e4] heading "Comments"' },
  { k: 'chg', v: '~ [e9] button  "reply"            (was "replying…")' },
  { k: 'add', v: '+ [e12] textbox "add comment" [focused]' },
  { k: 'del', v: '- [e3] link    "loading…"' },
  { k: 'memo', v: 'unchanged: nav, header, footer  (memoized)' },
] as const;

// ---------------------------------------------------------------------------
// Stat strip
// ---------------------------------------------------------------------------

export const STATS = [
  { n: '28', cap: 'MCP tools, JSON-RPC 2.0 over stdio' },
  { n: '10–50×', cap: 'fewer tokens on iterative turns' },
  { n: '0', cap: 'telemetry requests, ever' },
  { n: '1', cap: 'static binary · 0 runtimes' },
];

// ---------------------------------------------------------------------------
// Browsers (tiny data markers only)
// ---------------------------------------------------------------------------

export const BROWSERS = [
  { name: 'Edge', cls: 'b-edge' },
  { name: 'Brave', cls: 'b-brave' },
  { name: 'Chrome', cls: 'b-chrome' },
  { name: 'Vivaldi', cls: 'b-vivaldi' },
  { name: 'Chromium', cls: 'b-chromium' },
];

// ---------------------------------------------------------------------------
// What it does — grouped terminal transcripts
// ---------------------------------------------------------------------------

export interface Capability {
  idx: string;
  id: string;
  title: string;
  prose: string;
  termTitle: string;
  lines: Line[];
}

export const CAPABILITIES: Capability[] = [
  {
    idx: '01',
    id: 'discover',
    title: 'Discover & launch',
    prose:
      'Reads App Paths from the registry, finds every Chromium browser installed, and enumerates each profile from its Local State. Launch starts an isolated instance on a dynamic CDP port behind a lightweight background daemon.',
    termTitle: 'discover · launch',
    lines: [
      cmd('bxw list browsers'),
      raw('NAME    EXE                                                          USER DATA'),
      raw('edge    C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe  …\\Edge\\User Data'),
      raw('chrome  C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe         …\\Chrome\\User Data'),
      blank,
      cmd('bxw list profiles edge'),
      raw('DIR        NAME'),
      raw('Default    Person 1'),
      raw('Profile 1  Work'),
      blank,
      cmd('bxw launch edge https://example.com'),
      ok('launched Microsoft Edge agent instance (CDP ready: true)'),
    ],
  },
  {
    idx: '02',
    id: 'see',
    title: 'See the page',
    prose:
      'Walks the DOM accessibility tree, prunes generic and presentational noise, and assigns short sequential refs. Scope a subtree with --ref, locate nodes and their ancestors with --find, cap the cost with --budget.',
    termTitle: 'snapshot · query · read',
    lines: [
      cmd('bxw snapshot F0DBC61D --budget 400'),
      dim('Example Domain'),
      dim('https://example.com'),
      raw('[e1] heading "Example Domain"'),
      raw('[e2] paragraph "This domain is for use in illustrative examples in documents."'),
      raw('[e3] link "More information..."'),
      raw('[+ 6 more — snapshot --ref e1]'),
      blank,
      cmd('bxw query F0DBC61D --role link --name "More"'),
      raw('[e3] link "More information..."'),
      blank,
      cmd('bxw read F0DBC61D --max 400'),
      out('Example Domain'),
      out('This domain is for use in illustrative examples in documents. You may'),
      out('use this domain in literature without prior coordination or asking for'),
      out('permission.'),
    ],
  },
  {
    idx: '03',
    id: 'act',
    title: 'Act on refs',
    prose:
      'Each action resolves a ref (or a CSS selector) to a DOM node, computes its viewport centre, and dispatches real mouse and keyboard input. Every action answers with the semantic delta it caused — not a screenshot.',
    termTitle: 'click · fill · type · key',
    lines: [
      cmd('bxw click F0DBC61D e3'),
      ok('clicked e3 -> 4 nodes changed'),
      blank,
      cmd('bxw fill F0DBC61D e2 "agent@example.com"'),
      out('filled 1 field(s)'),
      blank,
      cmd('bxw type F0DBC61D "hello" --submit Enter'),
      raw('typed "hello"'),
      blank,
      cmd('bxw key F0DBC61D Control+A'),
      out('pressed Control+A'),
    ],
  },
  {
    idx: '04',
    id: 'debug',
    title: 'Debug the session',
    prose:
      'Console, network, storage, Core Web Vitals and device emulation, read from the same CDP session the agent is already driving. No second DevTools window, no copy-pasting request IDs.',
    termTitle: 'console · network · performance',
    lines: [
      cmd('bxw console F0DBC61D --level error --limit 5'),
      raw('TIME   LEVEL  MESSAGE                                     LOCATION'),
      raw('0:12   error  Uncaught TypeError: cart is not a function   app.js:42'),
      blank,
      cmd('bxw network F0DBC61D --filter api'),
      raw('ID  METHOD  STATUS  TYPE   DURATION  URL'),
      raw('41  GET     200     Fetch  112ms     https://example.com/api/items'),
      blank,
      cmd('bxw performance F0DBC61D'),
      out('{'),
      raw('  "ttfb": { "value": 142, "rating": "good" },'),
      raw('  "lcp": { "value": 1180, "rating": "good" },'),
      raw('  "dom_size": 412,'),
      raw('  "used_heap_bytes": 18432000'),
      out('}'),
    ],
  },
];

// ---------------------------------------------------------------------------
// Two modes
// ---------------------------------------------------------------------------

export const MODE_A_LINES: Line[] = [
  cmd('bxw launch edge https://example.com'),
  ok('launched Microsoft Edge agent instance (CDP ready: true)'),
  blank,
  cmd('bxw snapshot F0DBC61D'),
  raw('[e1] heading "Example Domain"'),
  raw('[e3] link "More information..."'),
  blank,
  cmd('bxw stop edge'),
  dim('daemon stopped · isolated profile kept under %LOCALAPPDATA%\\bxw\\profiles\\edge'),
];

export const MODE_B_LINES: Line[] = [
  cmd('bxw setup edge'),
  ok('✓ enabled remote debugging for Microsoft Edge in Local State'),
  dim('  1. Restart Microsoft Edge normally'),
  dim('  2. bxw open edge https://github.com --profile "Default"'),
  dim('  (revert anytime: bxw setup edge --revert)'),
  blank,
  cmd('bxw open edge https://github.com --profile "Default"'),
  raw('opened 9C2E1A44 in Default: GitHub (https://github.com)'),
  blank,
  cmd('bxw snapshot 9C2E1A44'),
  raw('[e1] link "Skip to content"'),
  raw('[e2] heading "Your repositories"'),
];

// ---------------------------------------------------------------------------
// Token-efficiency deep-dive
// ---------------------------------------------------------------------------

export const EFFICIENCY = [
  {
    idx: '01',
    id: 'diff',
    title: 'Diff snapshots',
    prose:
      'Every snapshot is cached as a baseline under state/<browser>/<tab>.json. The next turn diffs the fresh AXTree against it and emits only +, ~ and - lines, or the single word unchanged. On iterative turns that is 10–50× fewer tokens than resending the tree.',
    termTitle: 'baseline, then delta',
    lines: [
      cmd('bxw snapshot F0DBC61D'),
      raw('[e1] link    "Hacker News"'),
      raw('[e2] link    "new"'),
      raw('[e3] link    "past"'),
      raw('[e4] heading "Comments"'),
      raw('[e9] button  "reply"'),
      dim('… 14 nodes'),
      blank,
      cmd('bxw click F0DBC61D e7'),
      ok('clicked e7 -> 14 nodes changed'),
      blank,
      cmd('bxw snapshot F0DBC61D'),
      raw('  [e4] heading "Comments"'),
      raw('~ [e9] button  "reply"            (was "replying…")'),
      raw('+ [e12] textbox "add comment" [focused]'),
      raw('- [e3] link    "loading…"'),
      dim('unchanged: nav, header, footer  (memoized)'),
      blank,
      cmd('bxw snapshot F0DBC61D'),
      ok('unchanged'),
    ],
  },
  {
    idx: '02',
    id: 'blob',
    title: 'Content-addressed blob cache',
    prose:
      'Big artifacts — screenshots, full HTML — are written to disk under their SHA-256 and handed back as bxw://cache/<hash> URIs. MCP clients fetch them as resources; megabytes of base64 never enter the context window.',
    termTitle: 'screenshot → cache',
    lines: [
      cmd('bxw screenshot F0DBC61D'),
      out('%LOCALAPPDATA%\\bxw\\cache\\9f2c41d0…c41a.png  (bxw://cache/9f2c41d0…c41a)'),
    ],
  },
  {
    idx: '03',
    id: 'budget',
    title: 'Scope, search, and budgets',
    prose:
      'Pay only for the part of the page you need. --budget caps a snapshot and leaves drill-down markers where it elided nodes; --ref captures one subtree; --find returns matching nodes with their ancestors; read --max caps page text.',
    termTitle: 'bounded captures',
    lines: [
      cmd('bxw snapshot F0DBC61D --budget 400'),
      raw('[e1] heading "Example Domain"'),
      raw('[e3] link "More information..."'),
      raw('[+ 6 more — snapshot --ref e1]'),
      blank,
      cmd('bxw snapshot F0DBC61D --ref e1 --find "more"'),
      raw('[e3] link "More information..."'),
    ],
  },
];

export const LEDGER = [
  {
    what: 'Screenshot loop (the usual way)',
    cost: 'image tokens re-sent every turn; coordinates re-derived from pixels and drift when layout moves',
  },
  {
    what: 'bxw, first capture',
    cost: 'one accessibility tree, refs e1…eN, hashed and cached as the baseline',
  },
  {
    what: 'bxw, follow-up turns',
    cost: 'only + ~ - delta lines, or unchanged when nothing moved — 10–50× fewer tokens',
  },
];

// ---------------------------------------------------------------------------
// MCP
// ---------------------------------------------------------------------------

export const TOOL_GROUPS = [
  { name: 'Setup', note: 'find browsers, check the machine, start or attach', tools: ['doctor', 'list_browsers', 'setup', 'launch'] },
  { name: 'Read', note: 'observe the page without mutating it', tools: ['list_profiles', 'list_tabs', 'snapshot', 'query', 'read', 'screenshot', 'eval', 'wait'] },
  { name: 'Act', note: 'drive real input against refs', tools: ['open', 'goto', 'click', 'hover', 'drag', 'fill', 'type', 'key', 'upload', 'dialog', 'close_tab'] },
  { name: 'Debug', note: 'inspect what the page is doing', tools: ['console', 'network', 'storage', 'performance', 'emulate', 'cdp'] },
];

// Same JSON for all three clients; only the file path differs.
export const MCP_CONFIG = `{
  "mcpServers": {
    "bxw": {
      "command": "npx",
      "args": ["-y", "bxw", "mcp"]
    }
  }
}`;

export const MCP_CLIENTS = [
  {
    id: 'claude',
    label: 'Claude Desktop',
    slug: 'claude-desktop',
    path: '%APPDATA%\\Claude\\claude_desktop_config.json',
  },
  {
    id: 'cursor',
    label: 'Cursor',
    slug: 'cursor',
    path: '.cursor/mcp.json',
  },
  {
    id: 'antigravity',
    label: 'Antigravity',
    slug: 'antigravity',
    path: '%USERPROFILE%\\.gemini\\antigravity\\mcp_config.json',
  },
];

export const MCP_INSTALL_LINES: Line[] = [
  cmd('bxw mcp install'),
  out('detected: Claude Desktop, Cursor'),
  ok('registered "bxw" → npx -y bxw mcp'),
];

// ---------------------------------------------------------------------------
// CLI reference (descriptions taken from README.md “CLI Reference”)
// ---------------------------------------------------------------------------

export interface CliRow {
  cmd: string; // without the leading "bxw "
  desc: string;
}

export const CLI_GROUPS: { id: string; name: string; rows: CliRow[] }[] = [
  {
    id: 'env',
    name: 'Environment & browsers',
    rows: [
      { cmd: 'doctor', desc: 'Self-test machine environment, browsers, profiles, and daemons' },
      { cmd: 'list browsers', desc: 'List all installed Chromium browsers, binary paths, and user data directories' },
      { cmd: 'list profiles <browser>', desc: 'List all profile directories and human-readable names for a browser' },
      { cmd: 'setup <browser> [--revert]', desc: 'Toggle devtools.remote_debugging.user-enabled in Local State' },
      { cmd: 'stop <browser>', desc: 'Terminate the background daemon and disconnect CDP sessions' },
      { cmd: 'clean [--all]', desc: 'Clean cache, stale state, and logs' },
    ],
  },
  {
    id: 'session',
    name: 'Launch, tabs & navigation',
    rows: [
      { cmd: 'launch <browser> [url]', desc: 'Launch an isolated temporary agent instance on a dynamic CDP port' },
      { cmd: 'login <browser> [url]', desc: 'Open a persistent profile headed so you can log in once — the session persists across runs' },
      { cmd: 'list tabs [browser]', desc: 'List open tabs (tab ID, profile, title, URL) across connected instances' },
      { cmd: 'open <url> [--profile <name>] [--follow]', desc: 'Open a URL in a new tab, optionally targeting a specific profile' },
      { cmd: 'close-tab <tab>', desc: 'Close a single open tab' },
      { cmd: 'goto <tab> <url> [--follow]', desc: 'Navigate the tab to a new URL' },
      { cmd: 'wait <tab> [--selector s|--text t|--load|--ms N]', desc: 'Wait for a selector, text, load completion, or sleep' },
      { cmd: 'history [browser] [--since, --grep, --profile]', desc: 'Query the append-only navigation log (history/<browser>.jsonl)' },
      { cmd: 'context [browser] [--session id]', desc: 'View the durable session context summary (context/<session>.json)' },
    ],
  },
  {
    id: 'read',
    name: 'Read & observe',
    rows: [
      { cmd: 'snapshot <tab> [flags]', desc: 'Print an indented AXTree snapshot with e1, e2 refs. --budget <N> caps tokens with drill-down markers; unchanged ARIA landmarks are memoized; --ref scopes a subtree; --find locates nodes and their ancestors' },
      { cmd: 'query <tab> [flags]', desc: 'Filter and rank elements by role, name, text, and proximity (--role, --name, --text, --near, --limit)' },
      { cmd: 'read <tab> [--ref e12] [--max 20000]', desc: 'Read readable text content from the page or a subtree' },
      { cmd: 'screenshot <tab> [--out <file>]', desc: 'Capture a viewport PNG, saved to the content-addressed cache (bxw://cache/<hash>)' },
      { cmd: 'console <tab> [--level lvl] [--limit N]', desc: 'Tail captured console and error logs' },
      { cmd: 'network <tab> [--filter s] [--id reqID]', desc: 'Inspect captured network requests and responses' },
      { cmd: 'storage <tab>', desc: 'Inspect cookies, localStorage and sessionStorage' },
      { cmd: 'performance <tab>', desc: 'Audit Core Web Vitals (LCP, FCP, CLS, TTFB, DOM size, heap)' },
      { cmd: 'emulate <tab> [flags]', desc: 'Emulate mobile/desktop, network throttling, CPU, geolocation, color scheme' },
    ],
  },
  {
    id: 'act',
    name: 'Act & evaluate',
    rows: [
      { cmd: 'click <tab> <ref|sel> [--double] [--verbose]', desc: 'Click an element by snapshot ref or CSS selector; prints a semantic delta summary' },
      { cmd: 'hover <tab> <ref|sel> [--verbose]', desc: 'Hover the mouse over an element; prints a semantic delta summary' },
      { cmd: 'drag <tab> <from> <to> [--verbose]', desc: 'Drag an element to a destination element; prints a semantic delta summary' },
      { cmd: 'upload <tab> <ref|sel> <file>... [--verbose]', desc: 'Set files on an input[type=file] element; prints a semantic delta summary' },
      { cmd: 'fill <tab> <ref|sel> <val>... [--verbose]', desc: 'Focus, clear, and populate text into an input or textarea; prints a semantic delta' },
      { cmd: 'type <tab> <text> [--submit <k>] [--verbose]', desc: 'Type characters sequentially into the active element, with an optional submit key' },
      { cmd: 'key <tab> <combo> [--verbose]', desc: 'Dispatch a keypress (Enter, Tab, Escape, Control+A, …)' },
      { cmd: 'eval <tab> <expr>', desc: "Evaluate a JavaScript expression in the tab's execution context" },
      { cmd: 'cdp <tab> <Domain.method> [--params <json>]', desc: 'Send any raw Chrome DevTools Protocol command' },
      { cmd: 'dialog <tab> <accept|dismiss> [--text t]', desc: 'Respond to a JavaScript alert, confirm, or prompt dialog' },
    ],
  },
  {
    id: 'gov',
    name: 'Permissions, memory & agents',
    rows: [
      { cmd: 'perms [list|grant|revoke]', desc: 'Inspect and manage capability permissions' },
      { cmd: 'perms trust-all', desc: 'Auto-allow soft capabilities (new-site nav, downloads, unredacted reads) on every site; hard guardrails still prompt' },
      { cmd: 'perms untrust-all', desc: 'Revert trust-all so every site prompts again' },
      { cmd: 'mcp', desc: 'Speak Model Context Protocol (MCP) over stdio' },
      { cmd: 'mcp install [client]', desc: 'Automatically register the bxw MCP server with agent configurations' },
    ],
  },
];

export const CLI_COUNT = CLI_GROUPS.reduce((n, g) => n + g.rows.length, 0);

// ---------------------------------------------------------------------------
// Safe by design
// ---------------------------------------------------------------------------

export const SAFETY = [
  {
    id: 'S1',
    title: 'Zero telemetry',
    body:
      'No outbound internet requests, no analytics, no phone-home. bxw talks only to the local CDP endpoint of a browser you launched.',
  },
  {
    id: 'S2',
    title: 'No admin rights',
    body:
      'Runs entirely in user space. It never edits system or security policy under HKLM.',
  },
  {
    id: 'S3',
    title: 'Profile isolation',
    body:
      'Agent sessions default to isolated persistent profiles under %LOCALAPPDATA%\\bxw\\profiles\\. Your everyday profile is never driven unless you explicitly attach. Teardown only kills browser processes bound to bxw’s own profile directory.',
  },
  {
    id: 'S4',
    title: 'Risk-gated actions',
    body:
      'Sensitive capabilities are permission-gated per origin via bxw perms. Soft capabilities can be trusted; hard guardrails still prompt.',
    caps: ['form_submit', 'purchase', 'delete', 'download', 'enter_credentials', 'cross_origin_nav'],
  },
  {
    id: 'S5',
    title: 'Challenges are detected, never defeated',
    body:
      'bxw will not solve CAPTCHAs, bypass “I’m not a robot” checks, or spoof fingerprints and stealth flags. It detects a challenge and hands control back to a human. This is a permanent design line, not a missing feature.',
    permanent: true,
  },
];

export const PERMS_LINES: Line[] = [
  cmd('bxw perms list'),
  raw('ORIGIN               CAPABILITY  STATE    SCOPE  EXPIRES'),
  raw('https://github.com   download    granted  once   2026-12-19 21:40'),
  blank,
  cmd('bxw perms revoke download https://github.com'),
  out('revoked download for https://github.com'),
];

// ---------------------------------------------------------------------------
// Architecture
// ---------------------------------------------------------------------------

export const DAEMON_INTERNALS = [
  'WebSocket multiplexing over github.com/coder/websocket',
  'Typed CDP protocol via github.com/chromedp/cdproto',
  'AXTree walker with role / ARIA filtering',
  'Action dispatch: DOM node resolution → synthetic input',
  'Profile correlation via data: URL nonce probes',
  'Diff baselines in state/<browser>/<tab>.json',
  'Blob cache at bxw://cache/<sha256>',
  'Permissions, audit log, and session context store',
];

export const ARCH_ASCII = `┌────────────────────────────────────────────────────────────┐
│              AI Agent (Claude / Cursor / Antigravity)      │
└───────────────────────────┬────────────────────────────────┘
                            │ stdio MCP / CLI invocations
┌───────────────────────────▼────────────────────────────────┐
│                  bxw CLI & MCP Server                      │
└───────────────────────────┬────────────────────────────────┘
                            │ AF_UNIX socket RPC
┌───────────────────────────▼────────────────────────────────┐
│                       bxw Daemon                           │
│  - WebSocket multiplexing (github.com/coder/websocket)     │
│  - Typed CDP protocol (github.com/chromedp/cdproto)        │
│  - AXTree walker with role/aria filtering                  │
│  - Action dispatch (DOM node resolution & synthetic input) │
│  - Profile correlation via data: URL nonce probes          │
└───────────────────────────┬────────────────────────────────┘
                            │ CDP over WebSocket
┌───────────────────────────▼────────────────────────────────┐
│                  Chromium Browser                          │
│   (Microsoft Edge / Brave / Google Chrome / Vivaldi / …)   │
└────────────────────────────────────────────────────────────┘`;

export const TECH_FACTS = [
  ['Language', 'Go 1.23+ · clean-room · single static binary'],
  ['OS abstraction', 'osport.Platform port — core never branches on runtime.GOOS'],
  ['Windows adapter', 'internal/osport/platform_windows.go — registry, App Paths, Local State, Toolhelp32'],
  ['Other platforms', 'platform_other.go stub keeps Linux/macOS CI cross-compiling'],
  ['CDP', 'coder/websocket + chromedp/cdproto'],
  ['Platforms', 'Windows 10 & 11 · x64 and ARM64 (Surface / Snapdragon)'],
  ['MCP', 'JSON-RPC 2.0 over stdio · 28 tools · @facets-cloud/bx v0.4.1 parity'],
  ['License', 'MIT'],
];

// ---------------------------------------------------------------------------
// Install
// ---------------------------------------------------------------------------

export const INSTALL_TABS = [
  {
    id: 'npm',
    label: 'npm / npx',
    slug: 'npm-npx',
    title: 'npm · recommended for agents',
    lines: [
      cmt('# npm / npx (recommended for agents)'),
      cmd('npx bxw doctor'),
      cmd('npm install -g bxw'),
    ] as Line[],
  },
  {
    id: 'binary',
    label: 'Prebuilt binary',
    slug: 'prebuilt-binary',
    title: 'prebuilt · GitHub Releases',
    lines: [
      cmt('# Prebuilt Windows binary — from GitHub Releases'),
      cmt('# bxw_windows_amd64.zip   (Intel/AMD)'),
      cmt('# bxw_windows_arm64.zip   (Surface / Snapdragon)'),
      cmt('# extract bxw.exe to a folder on your PATH'),
    ] as Line[],
  },
  {
    id: 'source',
    label: 'From source',
    slug: 'from-source',
    title: 'source · Go toolchain',
    lines: [
      cmt('# from source'),
      cmd('git clone https://github.com/arnavxchaurasia/bxw.git'),
      cmd('cd bxw'),
      cmd('go build -o bxw.exe .'),
    ] as Line[],
  },
];

export const DOCTOR_LINES: Line[] = [
  cmd('bxw doctor'),
  dim('bxw doctor — 0.1.0'),
  raw('STATUS  CHECK                      DETAIL'),
  raw('ok      Microsoft Edge installed   …\\Edge\\Application\\msedge.exe'),
  raw('ok      Microsoft Edge profiles    2 profile(s)'),
  raw('info    Microsoft Edge daemon      stopped'),
  raw('info    permissions.json           not created yet'),
];

// ---------------------------------------------------------------------------
// Contribute
// ---------------------------------------------------------------------------

export const STARTER_TASKS = [
  {
    title: 'Add a Vivaldi profile-naming fixture to internal/browser',
    label: 'good first issue',
    note: 'Windows edge case: profile directory names vary across Vivaldi builds.',
  },
  {
    title: 'Write the Cline + Codex MCP client recipes for README',
    label: 'docs',
    note: 'Same JSON shape as the Claude Desktop block, different config path.',
  },
  {
    title: 'Exercise the platform_other.go stub in a Linux CI job',
    label: 'ci',
    note: 'Guards the hexagonal boundary: core must compile without the Windows adapter.',
  },
];

export const DEV_QUICKSTART: Line[] = [
  cmd('git clone https://github.com/arnavxchaurasia/bxw.git'),
  cmd('cd bxw'),
  cmd('go build -o bxw.exe .'),
  cmd('go test ./...'),
  cmd('bxw doctor'),
];

export const FLOW_LINKS = [
  { label: 'CONTRIBUTING.md', href: LINKS.contributing, note: 'code style, testing workflow, cross-compile rules' },
  { label: 'CODE_OF_CONDUCT.md', href: LINKS.coc, note: 'the contributor covenant we enforce' },
  { label: 'CHANGELOG.md', href: LINKS.changelog, note: 'Keep a Changelog · SemVer' },
  { label: 'SECURITY.md', href: LINKS.security, note: 'loopback threat model and the two modes' },
];
