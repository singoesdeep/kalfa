/**
 * A minimal DOM for running the panel's view modules in node: enough of
 * Node, Element and document for `dom.js`, `components.js`, `viewers.js` and
 * the views to build their trees, and for a test to search them. Not a
 * browser: no layout, no CSS, no parsing of markup (which the panel never
 * does anyway).
 */

type Listener = (ev: { type: string; target: StubElement; preventDefault(): void }) => unknown;

export class StubNode {
  childNodes: StubNode[] = [];
  parentNode: StubElement | null = null;

  get firstChild(): StubNode | null {
    return this.childNodes[0] ?? null;
  }

  get nextSibling(): StubNode | null {
    const siblings = this.parentNode?.childNodes;
    return siblings?.[siblings.indexOf(this) + 1] ?? null;
  }

  get textContent(): string {
    return this.childNodes.map((c) => c.textContent).join('');
  }

  set textContent(value: string) {
    for (const c of [...this.childNodes]) this.removeChild(c);
    if (value !== '' && value !== null && value !== undefined) this.append(String(value));
  }

  append(...nodes: Array<StubNode | string>): void {
    for (const n of nodes) this.insertBefore(typeof n === 'string' ? new StubText(n) : n, null);
  }

  appendChild(node: StubNode): StubNode {
    this.insertBefore(node, null);
    return node;
  }

  insertBefore(node: StubNode, ref: StubNode | null): StubNode {
    node.remove();
    node.parentNode = this as unknown as StubElement;
    const at = ref ? this.childNodes.indexOf(ref) : -1;
    if (at === -1) this.childNodes.push(node);
    else this.childNodes.splice(at, 0, node);
    return node;
  }

  removeChild(node: StubNode): StubNode {
    if (document.activeElement !== document.body) {
      for (let at = document.activeElement as unknown as StubNode | null; at; at = at.parentNode) {
        if (at === node) {
          (document.body as unknown as StubElement).focus();
          break;
        }
      }
    }
    const at = this.childNodes.indexOf(node);
    if (at !== -1) this.childNodes.splice(at, 1);
    node.parentNode = null;
    return node;
  }

  remove(): void {
    this.parentNode?.removeChild(this);
  }

  replaceChildren(...nodes: Array<StubNode | string>): void {
    this.textContent = '';
    this.append(...nodes);
  }
}

export class StubText extends StubNode {
  constructor(public data: string) {
    super();
  }

  override get textContent(): string {
    return this.data;
  }

  override set textContent(value: string) {
    this.data = value;
  }
}

/** `tag.class.class`, `[attr="v"]`; descendant combinator by spaces. */
function matchesCompound(el: StubElement, compound: string): boolean {
  const attr = compound.match(/^\[([a-z-]+)(?:="([^"]*)")?\]$/);
  if (attr) return attr[2] === undefined ? el.hasAttribute(attr[1]!) : el.getAttribute(attr[1]!) === attr[2];
  const [tag, ...classes] = compound.split('.');
  if (tag && tag !== el.tagName.toLowerCase()) return false;
  return classes.every((c) => el.classList.contains(c));
}

function matches(el: StubElement, selector: string): boolean {
  return selector.split(',').some((one) => {
    const parts = one.trim().split(/\s+/);
    if (!matchesCompound(el, parts[parts.length - 1]!)) return false;
    let at: StubElement | null = el.parentNode;
    for (let i = parts.length - 2; i >= 0; i -= 1) {
      while (at && !matchesCompound(at, parts[i]!)) at = at.parentNode;
      if (!at) return false;
      at = at.parentNode;
    }
    return true;
  });
}

export class StubElement extends StubNode {
  readonly attributes = new Map<string, string>();
  readonly dataset: Record<string, string> = {};
  readonly listeners = new Map<string, Listener[]>();
  readonly style: Record<string, string> = {};
  value = '';
  checked = false;
  hidden = false;
  returnValue = '';
  scrollTop = 0;
  scrollHeight = 0;
  clientHeight = 0;

  constructor(readonly tagName: string) {
    super();
  }

  get id(): string {
    return this.getAttribute('id') ?? '';
  }

  set id(v: string) {
    this.setAttribute('id', v);
  }

  get open(): boolean {
    return this.hasAttribute('open');
  }

  set open(v: boolean) {
    if (v) this.setAttribute('open', '');
    else this.removeAttribute('open');
  }

  get classList() {
    const list = () => (this.getAttribute('class') ?? '').split(/\s+/).filter(Boolean);
    return {
      contains: (c: string) => list().includes(c),
      add: (c: string) => this.setAttribute('class', [...new Set([...list(), c])].join(' ')),
      remove: (c: string) => this.setAttribute('class', list().filter((x) => x !== c).join(' ')),
    };
  }

  setAttribute(name: string, value: string): void {
    this.attributes.set(name, String(value));
  }

  getAttribute(name: string): string | null {
    return this.attributes.get(name) ?? null;
  }

  hasAttribute(name: string): boolean {
    return this.attributes.has(name);
  }

  removeAttribute(name: string): void {
    this.attributes.delete(name);
  }

  addEventListener(type: string, fn: Listener): void {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn]);
  }

  /** Call every listener for `type`; resolves after async listeners settle. */
  async dispatch(type: string): Promise<void> {
    for (const fn of this.listeners.get(type) ?? []) await fn({ type, target: this, preventDefault() {} });
  }

  querySelectorAll(selector: string): StubElement[] {
    const out: StubElement[] = [];
    const walk = (n: StubNode): void => {
      for (const c of n.childNodes) {
        if (c instanceof StubElement) {
          if (matches(c, selector)) out.push(c);
          walk(c);
        }
      }
    };
    walk(this);
    return out;
  }

  querySelector(selector: string): StubElement | null {
    return this.querySelectorAll(selector)[0] ?? null;
  }

  closest(selector: string): StubElement | null {
    let at: StubElement | null = this;
    while (at && !matches(at, selector)) at = at.parentNode;
    return at;
  }

  scrollIntoView(): void {}
  focus(): void {
    for (let at: StubNode | null = this; at; at = at.parentNode) {
      if (at === (document.body as unknown as StubElement)) {
        (document as unknown as { activeElement: StubElement }).activeElement = this;
        return;
      }
    }
  }
  showModal(): void {}
  close(): void {}
}

/** Install the stub as the global DOM. Returns the document's body. */
export function installDom(): StubElement {
  const body = new StubElement('body');
  const g = globalThis as Record<string, unknown>;
  g['Node'] = StubNode;
  g['Element'] = StubElement;
  g['CSS'] = { escape: (s: string) => s };
  g['document'] = {
    body,
    activeElement: body,
    createElement: (tag: string) => new StubElement(tag),
    createElementNS: (_ns: string, tag: string) => new StubElement(tag),
    createTextNode: (data: string) => new StubText(data),
    getElementById: (id: string) => body.querySelector(`[id="${id}"]`),
  };
  return body;
}
