// The files a non-build task made, as the Run view shows them: images in
// place, text in the viewers History uses, everything else as a download.
//
// A model made these files. An image element cannot send the panel's token, so
// the page fetches the bytes and shows them through a blob URL (ADR 0351). A
// blob URL has the panel's own origin: only the image types below ever get one
// with their type, and a download is typed so that no browser renders it.

import { h, mount } from './dom.js';
import { button, disclosure, notice } from './components.js';
import { markdownView, plainText, truncatedNotice } from './viewers.js';

const IMAGE_NAME = /\.(?:png|jpe?g|gif|webp)$/i;
const TEXT_NAME = /\.(?:md|markdown|txt|csv|tsv|json|ya?ml)$/i;
const MARKDOWN_NAME = /\.(?:md|markdown)$/i;
const IMAGE_TYPES = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp']);
/** How much of a text product is shown, as for an artifact file. */
const TEXT_LIMIT = 2 * 1024 * 1024;

/**
 * The products of one task: `{ el, close }`. `close()` revokes every blob URL,
 * and nothing that arrives after it makes a new one.
 */
export function productList(api, { runId, taskId, commit, paths }) {
  const urls = new Set();
  let open = true;

  const blobUrl = (blob, type) => {
    const url = URL.createObjectURL(new Blob([blob], { type }));
    urls.add(url);
    return url;
  };
  const read = (path) => api.file(`/api/runs/${encodeURIComponent(runId)}/product?task=${encodeURIComponent(taskId)}&path=${encodeURIComponent(path)}`);

  /** Fill `host` with what `show(file)` makes of the product, or say why it cannot, with a way to try again. */
  async function fill(host, path, show) {
    mount(host, h('p', { class: 'muted' }, 'Loading…'));
    try {
      const nodes = await show(await read(path));
      if (open) mount(host, nodes);
    } catch (err) {
      if (open) mount(host, notice(`Could not read ${path}: ${err.message}`, 'error'), button('Try again', { small: true, onClick: () => fill(host, path, show) }));
    }
  }

  function download(path) {
    const host = h('div', { class: 'product-body' });
    let url = null;
    const save = () => h('a', { href: url, download: path.split('/').pop() }, 'Save the file').click();
    const get = () =>
      url
        ? save()
        : fill(host, path, ({ blob }) => {
            if (!open) return null;
            url = blobUrl(blob, 'application/octet-stream');
            save();
            return null;
          });
    return [button('Download', { small: true, onClick: get }), host];
  }

  function image(path) {
    const host = h('div', { class: 'product-body' });
    void fill(host, path, ({ type, blob }) => {
      if (!open) return null;
      if (!IMAGE_TYPES.has(type)) return [notice('This file does not hold the image its name says, so it is not shown.'), download(path)];
      return h('img', { class: 'product-image', src: blobUrl(blob, type), alt: path });
    });
    return [h('span', { class: 'mono' }, path), host];
  }

  function text(path) {
    const host = h('div', { class: 'viewer' });
    const d = disclosure(h('span', { class: 'mono' }, path), host);
    d.addEventListener('toggle', () => {
      if (!d.open || host.firstChild) return;
      return fill(host, path, async ({ type, blob }) => {
        if (type !== 'text/plain') return [notice('This file is not readable text.'), download(path)];
        const shown = await blob.slice(0, TEXT_LIMIT).text();
        return [truncatedNotice({ truncated: blob.size > TEXT_LIMIT, size: blob.size, text: shown }), MARKDOWN_NAME.test(path) ? markdownView(shown) : plainText(shown)];
      });
    });
    return d;
  }

  const item = (path) => {
    if (!commit) return h('span', { class: 'mono' }, path);
    if (IMAGE_NAME.test(path)) return image(path);
    if (TEXT_NAME.test(path)) return text(path);
    return [h('span', { class: 'mono' }, path), download(path)];
  };

  return {
    el: h(
      'div',
      { class: 'section' },
      commit ? null : h('p', { class: 'muted' }, 'The run has no commit of this task, so the panel can only name its files.'),
      h('ul', { class: 'product-list' }, paths.map((path) => h('li', { class: 'product' }, item(path)))),
    ),
    close() {
      open = false;
      for (const url of urls) URL.revokeObjectURL(url);
      urls.clear();
    },
  };
}
