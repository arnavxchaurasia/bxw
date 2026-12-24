// bxw site — the whole client runtime. No framework, no dependencies.
// Responsibilities: copy buttons, ARIA tabs, diff reveal, CLI filter, live GitHub stats.

const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');
const root = document.documentElement;

/* ------------------------------------------------------------------ in-page anchors */
// Sections below the fold use `content-visibility: auto` (see global.css). That makes
// their height an estimate until rendered, so a raw fragment jump can land far off the
// target on tall pages. Lay everything out for the jump, scroll, then let the browser
// skip off-screen sections again (it remembers their real heights).
let restoreCv = 0;
function jumpTo(hash, push) {
  const id = decodeURIComponent(String(hash || '').replace(/^#/, ''));
  const target = id ? document.getElementById(id) : null;
  if (!target) return false;
  root.classList.add('cv-off');
  void document.body.offsetHeight;
  // instant: the jump must not animate while sections below us are still un-skipped
  if (id === 'top') window.scrollTo({ top: 0, behavior: 'instant' });
  else target.scrollIntoView({ block: 'start', behavior: 'instant' });
  if (push) history.pushState(null, '', `#${id}`);
  window.clearTimeout(restoreCv);
  restoreCv = window.setTimeout(() => {
    requestAnimationFrame(() => requestAnimationFrame(() => root.classList.remove('cv-off')));
  }, 60);
  return true;
}

document.addEventListener('click', (e) => {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const link = e.target instanceof Element ? e.target.closest('a[href^="#"]') : null;
  if (!link) return;
  const hash = link.getAttribute('href');
  if (!hash || hash === '#') return;
  if (jumpTo(hash, true)) e.preventDefault();
});

window.addEventListener('hashchange', () => {
  jumpTo(location.hash, false);
});

if (location.hash) {
  jumpTo(location.hash, false);
}

/* ------------------------------------------------------------------ clipboard */
async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    /* fall through to the legacy path */
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '0';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  } catch {
    return false;
  }
}

function textForCopy(btn) {
  const src = document.getElementById(btn.dataset.copyFrom || '');
  if (!src) return '';
  if (btn.dataset.copyMode === 'text') {
    const lines = src.querySelectorAll('.ln');
    return lines.length ? [...lines].map((n) => n.textContent).join('\n') : src.textContent.trim();
  }
  // commands only: prompt characters (PS C:\>) and comments are never copied
  const cmds = src.querySelectorAll('.cp');
  return [...cmds].map((n) => n.textContent.trim()).join('\n');
}

document.addEventListener('click', async (e) => {
  const btn = e.target instanceof Element ? e.target.closest('button.copy-btn') : null;
  if (!btn) return;
  const text = textForCopy(btn);
  if (!text) return;
  const ok = await copyText(text);
  const label = btn.dataset.label || (btn.textContent || 'copy').trim();
  btn.dataset.label = label;
  btn.textContent = ok ? 'copied' : 'press ctrl+c';
  btn.dataset.copied = ok ? 'true' : 'false';
  window.clearTimeout(Number(btn.dataset.timer || 0));
  btn.dataset.timer = String(
    window.setTimeout(() => {
      btn.textContent = label;
      delete btn.dataset.copied;
    }, 1600),
  );
});

/* ------------------------------------------------------------------ tabs */
document.querySelectorAll('[data-tabs]').forEach((root) => {
  const tabs = [...root.querySelectorAll('[role="tab"]')];
  const panels = tabs.map((t) => document.getElementById(t.getAttribute('aria-controls') || ''));
  if (!tabs.length) return;

  const select = (index, focus) => {
    tabs.forEach((tab, i) => {
      const on = i === index;
      tab.setAttribute('aria-selected', on ? 'true' : 'false');
      tab.tabIndex = on ? 0 : -1;
      const panel = panels[i];
      if (panel) panel.hidden = !on;
    });
    if (focus) tabs[index].focus();
  };

  tabs.forEach((tab, i) => {
    tab.addEventListener('click', () => select(i, false));
    tab.addEventListener('keydown', (e) => {
      let next = null;
      if (e.key === 'ArrowRight') next = (i + 1) % tabs.length;
      else if (e.key === 'ArrowLeft') next = (i - 1 + tabs.length) % tabs.length;
      else if (e.key === 'Home') next = 0;
      else if (e.key === 'End') next = tabs.length - 1;
      if (next !== null) {
        e.preventDefault();
        select(next, true);
      }
    });
  });
});

/* ------------------------------------------------------------------ diff reveal */
const diffs = [...document.querySelectorAll('[data-diff]')];

function finalizeDiff(diff) {
  diff.classList.add('is-revealed');
  diff.querySelectorAll('[data-count]').forEach((el) => {
    el.textContent = el.dataset.count || '0';
  });
}

function revealDiff(diff) {
  diff.classList.add('is-revealed');
  diff.querySelectorAll('[data-count]').forEach((el, i) => {
    const target = parseInt(el.dataset.count || '0', 10) || 0;
    const start = performance.now() + 120 + i * 95;
    const dur = 240;
    const tick = (now) => {
      const p = Math.min(1, Math.max(0, (now - start) / dur));
      el.textContent = String(Math.round(target * p));
      if (p < 1) requestAnimationFrame(tick);
      else el.textContent = String(target);
    };
    requestAnimationFrame(tick);
  });
}

if (diffs.length) {
  if (reduceMotion.matches || !('IntersectionObserver' in window)) {
    diffs.forEach(finalizeDiff);
  } else {
    const io = new IntersectionObserver(
      (entries, obs) => {
        entries.forEach((entry) => {
          if (!entry.isIntersecting) return;
          obs.unobserve(entry.target);
          revealDiff(entry.target);
        });
      },
      { threshold: 0.35 },
    );
    diffs.forEach((diff) => {
      diff.querySelectorAll('[data-count]').forEach((el) => {
        el.textContent = '0';
      });
      io.observe(diff);
    });
  }
}

/* ------------------------------------------------------------------ CLI filter */
const cli = document.querySelector('[data-cli]');
if (cli) {
  const input = cli.querySelector('[data-cli-input]');
  const clear = cli.querySelector('[data-cli-clear]');
  const count = cli.querySelector('[data-cli-count]');
  const empty = cli.querySelector('[data-cli-empty]');
  const groups = [...cli.querySelectorAll('[data-cli-group]')];
  const rows = [...cli.querySelectorAll('[data-cli-row]')];
  const total = rows.length;

  const apply = () => {
    const q = (input.value || '').trim().toLowerCase();
    let shown = 0;
    groups.forEach((g) => {
      let gShown = 0;
      g.querySelectorAll('[data-cli-row]').forEach((r) => {
        const hit = !q || (r.dataset.search || '').includes(q);
        r.hidden = !hit;
        if (hit) gShown++;
      });
      shown += gShown;
      g.hidden = gShown === 0;
      g.open = true;
    });
    if (count) count.textContent = `${shown} / ${total} commands`;
    if (empty) {
      empty.hidden = shown !== 0;
      empty.textContent = shown !== 0 ? '' : `no command matches “${input.value.trim()}”.`;
    }
    if (clear) clear.hidden = q.length === 0;
  };

  if (input) {
    input.addEventListener('input', apply);
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && input.value) {
        input.value = '';
        apply();
      }
    });
    if (clear) {
      clear.addEventListener('click', () => {
        input.value = '';
        apply();
        input.focus();
      });
    }
    apply();
  }
}

/* ------------------------------------------------------------------ live GitHub data (cached in sessionStorage, static fallback) */
const repoSlug = document.body.dataset.repo;
const CACHE_KEY = `bxw-gh:${repoSlug}`;
const CACHE_TTL = 30 * 60 * 1000;

const fmt = (n) => {
  if (!Number.isFinite(n)) return '';
  return n >= 10000 ? new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(n) : n.toLocaleString('en-US');
};

function applyRepoStats(d) {
  if (!d || typeof d !== 'object') return;
  const vals = { stars: d.stargazers_count, forks: d.forks_count, watchers: d.subscribers_count };
  document.querySelectorAll('[data-gh]').forEach((el) => {
    const k = el.dataset.gh || '';
    const v = vals[k];
    if (Number.isFinite(v)) {
      el.textContent = fmt(v);
      if (el.getAttribute('aria-label')) el.setAttribute('aria-label', `${v} ${k}`);
    }
  });
}

async function fetchJson(url) {
  const ctrl = new AbortController();
  const timer = window.setTimeout(() => ctrl.abort(), 7000);
  try {
    const res = await fetch(url, { headers: { Accept: 'application/vnd.github+json' }, signal: ctrl.signal });
    if (!res.ok) return null;
    return await res.json();
  } catch {
    return null;
  } finally {
    window.clearTimeout(timer);
  }
}

function renderIssues(items) {
  const list = document.getElementById('issues-list');
  const src = document.getElementById('issues-src');
  if (!list || !items || !items.length) return;
  const frag = document.createDocumentFragment();
  items.slice(0, 4).forEach((it) => {
    const li = document.createElement('li');
    li.className = 'issue';
    const a = document.createElement('a');
    a.href = it.html_url;
    a.rel = 'noopener';
    a.target = '_blank';
    a.textContent = `#${it.number} ${it.title}`;
    const tag = document.createElement('span');
    tag.className = 'tag';
    const names = (it.labels || []).map((l) => (typeof l === 'string' ? l : l.name || ''));
    tag.textContent = names.filter((n) => /good first issue|help wanted/i.test(n)).join(' · ') || 'issue';
    li.append(a, tag);
    frag.appendChild(li);
  });
  list.replaceChildren(frag);
  if (src) src.textContent = 'live from the GitHub API · open issues labeled good first issue / help wanted';
}

async function loadGitHub() {
  if (!repoSlug) return;
  try {
    const cached = JSON.parse(sessionStorage.getItem(CACHE_KEY) || 'null');
    if (cached && Date.now() - cached.t < CACHE_TTL) {
      applyRepoStats(cached.repo);
      if (cached.issues) renderIssues(cached.issues);
      if (cached.repo && cached.issues !== undefined) return;
    }
  } catch {
    /* ignore malformed cache */
  }

  const base = `https://api.github.com/repos/${repoSlug}`;
  const [repo, gf, hw] = await Promise.all([
    fetchJson(base),
    fetchJson(`${base}/issues?state=open&labels=good%20first%20issue&per_page=4&sort=created&direction=desc`),
    fetchJson(`${base}/issues?state=open&labels=help%20wanted&per_page=4&sort=created&direction=desc`),
  ]);

  if (repo) applyRepoStats(repo);

  const seen = new Set();
  const issues = [...(Array.isArray(gf) ? gf : []), ...(Array.isArray(hw) ? hw : [])]
    .filter((i) => i && !i.pull_request && !seen.has(i.id) && seen.add(i.id))
    .sort((a, b) => String(b.created_at).localeCompare(String(a.created_at)));
  if (issues.length) renderIssues(issues);

  try {
    sessionStorage.setItem(CACHE_KEY, JSON.stringify({ t: Date.now(), repo: repo || null, issues: issues.length ? issues : null }));
  } catch {
    /* storage full or blocked; no problem */
  }
}

const contribute = document.getElementById('contribute');
if (repoSlug && contribute && 'IntersectionObserver' in window) {
  const ghIO = new IntersectionObserver(
    (entries, obs) => {
      if (entries.some((en) => en.isIntersecting)) {
        obs.disconnect();
        loadGitHub();
      }
    },
    { rootMargin: '400px 0px' },
  );
  ghIO.observe(contribute);
} else if (repoSlug) {
  loadGitHub();
}
