// One escape function for every value the shell writes into the document. All
// answered values pass through it, so a manifest or a page can never turn its
// text into document structure.

// escapeHtml keeps a value out of the document's markup.
export function escapeHtml(value) {
  return String(value ?? "").replace(/[&<>"']/g, (character) => {
    switch (character) {
      case "&":
        return "&amp;";
      case "<":
        return "&lt;";
      case ">":
        return "&gt;";
      case '"':
        return "&quot;";
      default:
        return "&#39;";
    }
  });
}

// glyphOf renders a desktop tile's pictogram. Known identities get a small
// outline glyph; anything else keeps its first character, so a page or an
// application the shell has not met still gets a stable mark.
const GLYPHS = {
  terminal: '<path d="M3 5.2 6.8 8 3 10.8"/><path d="M8.6 11.4h4.4"/>',
  appstore:
    '<rect x="3" y="3" width="4.2" height="4.2" rx="1"/><rect x="8.8" y="3" width="4.2" height="4.2" rx="1"/><rect x="3" y="8.8" width="4.2" height="4.2" rx="1"/><rect x="8.8" y="8.8" width="4.2" height="4.2" rx="1"/>',
  reports: '<path d="M4 12.4V8.6"/><path d="M8 12.4V4.6"/><path d="M12 12.4V7"/>',
  files: '<path d="M3 4.6h4l1.3 1.7H13v6.1H3z"/>',
  notes: '<path d="m4.2 12 .9-3.1 4.5-4.5 2.2 2.2-4.5 4.5z"/><path d="m9.3 4.7 1.6-1.6 2.2 2.2-1.6 1.6"/>',
  settings:
    '<circle cx="8" cy="8" r="2.2"/><path d="M8 2.6v1.6M8 11.8v1.6M2.6 8h1.6M11.8 8h1.6M4.2 4.2l1.1 1.1M10.7 10.7l1.1 1.1M11.8 4.2 10.7 5.3M5.3 10.7 4.2 11.8"/>',
  diagnostics: '<path d="M2.8 8h2.4l1.4-3.4 2.6 6.8 1.5-3.4h2.5"/>',
  tasks: '<path d="M3 4.4h1.6M3 8h1.6M3 11.6h1.6"/><path d="M6.4 4.4H13M6.4 8H13M6.4 11.6H13"/>',
  storage:
    '<ellipse cx="8" cy="4.4" rx="5" ry="1.9"/><path d="M3 4.4v7.2c0 1 2.2 1.9 5 1.9s5-.9 5-1.9V4.4"/><path d="M3 8c0 1 2.2 1.9 5 1.9s5-.9 5-1.9"/>',
  network:
    '<circle cx="8" cy="8" r="2"/><circle cx="3.4" cy="4" r="1.2"/><circle cx="12.6" cy="4" r="1.2"/><circle cx="3.4" cy="12" r="1.2"/><circle cx="12.6" cy="12" r="1.2"/><path d="m4.4 4.9 2 1.7M11.6 4.9 9.6 6.6M4.4 11.1l2-1.7M11.6 11.1 9.6 9.4"/>',
  backup:
    '<path d="M4.4 11.8a2.6 2.6 0 0 1-.4-5.2 3.6 3.6 0 0 1 6.9-.8 2.7 2.7 0 0 1 .9 5.3"/><path d="M8 8.4v4.2M6.4 11l1.6 1.6 1.6-1.6"/>',
  updater: '<path d="M8 3v7M5.2 7.2 8 10l2.8-2.8"/><path d="M3.8 12.4h8.4"/>',
  notification:
    '<path d="M10 2.8a4 4 0 0 0-4 4v2.4l-1.2 2a.7.7 0 0 0 .6 1h9.2a.7.7 0 0 0 .6-1l-1.2-2V6.8a4 4 0 0 0-2-3.4"/><path d="M6.9 13.2a1.6 1.6 0 0 0 2.2 0"/>',
};

export function glyphOf(id, fallback) {
  const path = GLYPHS[String(id ?? "")];
  if (!path) return escapeHtml(fallback);
  return `<svg viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">${path}</svg>`;
}
