// Forge links of the task page: the URL bases come from the task read (forge_links), the commits a task owns from
// known_shas. Without links every reference stays plain text.
const SHA = /\b[0-9a-f]{7,40}\b/g;
const PR_REF = /\bPR #(\d+)\b/g;
const SHORT = 7;

export const shortSha = (sha) => (sha || '').slice(0, SHORT);

const escapeBranch = (b) => b.split('/').map(encodeURIComponent).join('/');

// refHref is the URL of one reference of kind pr, commit, branch or run; empty when the forge gives none.
export function refHref(links, kind, value) {
  const base = links && links[kind];
  if (!base || value === undefined || value === null || value === '') return '';
  return base + (kind === 'branch' ? escapeBranch(String(value)) : encodeURIComponent(String(value)));
}

// isTaskSha tells whether hex is a short or full form of a commit the task knows.
export function isTaskSha(hex, shas) {
  return (shas || []).some((s) => s.length >= SHORT && (s.startsWith(hex) || hex.startsWith(s)));
}

// linkSegments splits text into {text} and {text, href} parts: a SHA of the task and the task's own "PR #n" link,
// every other word stays as it is.
export function linkSegments(text, ctx) {
  const { links, shas, pr } = ctx || {};
  const hits = [];
  if (links && links.commit) {
    for (const m of text.matchAll(SHA)) {
      if (isTaskSha(m[0], shas)) hits.push({ at: m.index, text: m[0], href: refHref(links, 'commit', m[0]) });
    }
  }
  if (links && links.pr && pr) {
    for (const m of text.matchAll(PR_REF)) {
      if (Number(m[1]) === pr) hits.push({ at: m.index, text: m[0], href: refHref(links, 'pr', pr) });
    }
  }
  hits.sort((a, b) => a.at - b.at);
  const out = [];
  let pos = 0;
  for (const h of hits) {
    if (h.at < pos) continue;
    if (h.at > pos) out.push({ text: text.slice(pos, h.at) });
    out.push({ text: h.text, href: h.href });
    pos = h.at + h.text.length;
  }
  if (pos < text.length) out.push({ text: text.slice(pos) });
  return out;
}
