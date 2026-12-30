// A minimal DOM for running the panel's modules in node: enough of Node,
// Element and document for them to build their trees and for a test to search
// them. Not a browser: no layout, no CSS, no parsing of markup.

class StubNode {
  childNodes = [];
  parentNode = null;

  get firstChild() {
    return this.childNodes[0] ?? null;
  }

  get nextSibling() {
    const siblings = this.parentNode?.childNodes;
    return siblings?.[siblings.indexOf(this) + 1] ?? null;
  }

  get textContent() {
    return this.childNodes.map((c) => c.textContent).join('');
  }

  set textContent(value) {
    for (const c of [...this.childNodes]) this.removeChild(c);
    if (value !== '') this.append(String(value));
  }

  append(...nodes) {
    for (const n of nodes) this.insertBefore(typeof n === 'string' ? new StubText(n) : n, null);
  }

  insertBefore(node, ref) {
    node.remove();
    node.parentNode = this;
    const at = ref ? this.childNodes.indexOf(ref) : -1;
    if (at === -1) this.childNodes.push(node);
    else this.childNodes.splice(at, 0, node);
    return node;
  }

  removeChild(node) {
    this.childNodes.splice(this.childNodes.indexOf(node), 1);
    node.parentNode = null;
    return node;
  }

  remove() {
    this.parentNode?.removeChild(this);
  }
}

class StubText extends StubNode {
  constructor(data) {
    super();
    this.data = data;
  }

  get textContent() {
    return this.data;
  }
}

/** `tag.class.class`, with descendants by spaces. */
function matches(el, selector) {
  const compound = (e, one) => {
    const [tag, ...classes] = one.split('.');
    return (!tag || tag === e.tagName) && classes.every((c) => e.classList.contains(c));
  };
  const parts = selector.split(/\s+/);
  if (!compound(el, parts.pop())) return false;
  let at = el.parentNode;
  while (parts.length) {
    const want = parts.pop();
    while (at && !compound(at, want)) at = at.parentNode;
    if (!at) return false;
    at = at.parentNode;
  }
  return true;
}

export class StubElement extends StubNode {
  attributes = new Map();
  dataset = {};
  listeners = new Map();
  hidden = false;
  scrollTop = 0;
  scrollHeight = 0;
  clientHeight = 0;

  constructor(tagName) {
    super();
    this.tagName = tagName;
  }

  get open() {
    return this.attributes.has('open');
  }

  set open(v) {
    if (v) this.attributes.set('open', '');
    else this.attributes.delete('open');
  }

  get classList() {
    const list = (this.getAttribute('class') ?? '').split(/\s+/);
    return { contains: (c) => list.includes(c) };
  }

  setAttribute(name, value) {
    this.attributes.set(name, String(value));
  }

  getAttribute(name) {
    return this.attributes.get(name) ?? null;
  }

  addEventListener(type, fn) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn]);
  }

  /** Call every listener for `type`; resolves after async listeners settle. */
  async dispatch(type) {
    for (const fn of this.listeners.get(type) ?? []) await fn({ type, target: this, preventDefault() {} });
  }

  /** Every element the page clicks itself, which is how it saves a file. */
  static clicked = [];

  click() {
    StubElement.clicked.push(this);
  }

  querySelectorAll(selector) {
    const out = [];
    const walk = (n) => {
      for (const c of n.childNodes) {
        if (!(c instanceof StubElement)) continue;
        if (matches(c, selector)) out.push(c);
        walk(c);
      }
    };
    walk(this);
    return out;
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] ?? null;
  }

  closest(selector) {
    let at = this;
    while (at && !matches(at, selector)) at = at.parentNode;
    return at;
  }
}

globalThis.Node = StubNode;
globalThis.Element = StubElement;
globalThis.document = {
  body: new StubElement('body'),
  createElement: (tag) => new StubElement(tag),
  createElementNS: (_ns, tag) => new StubElement(tag),
  createTextNode: (data) => new StubText(data),
};
