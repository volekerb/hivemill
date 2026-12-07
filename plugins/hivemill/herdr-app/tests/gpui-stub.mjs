// A stand-in for the app's "gpui-kit" and "gpui-base": every element is a recorder. Tests render the dashboard, then look
// for an element by id, read its visible text and call its click handler. Styling calls are accepted and ignored.
class Node {
  constructor() {
    this.kids = [];
    this.click = null;
    this.nid = null;
  }
  id(x) {
    this.nid = x;
    return this;
  }
  on_click(f) {
    this.click = f;
    return this;
  }
  child(c) {
    if (c != null && c !== false) this.kids.push(c);
    return this;
  }
  children(a) {
    for (const c of a ?? []) this.child(c);
    return this;
  }
  when(c, f) {
    return c ? f(this) : this;
  }
}
const node = () =>
  new Proxy(new Node(), {
    get(t, k, r) {
      if (typeof k === "symbol") return undefined;
      if (k in t) return typeof t[k] === "function" ? t[k].bind(r) : t[k];
      return () => r;
    },
  });
export class View {}
export const div = node;
export const svg = node;
export const v_flex = node;
export const h_flex = node;

export const find = (n, id) => {
  if (n == null || typeof n !== "object") return null;
  if (n.nid === id) return n;
  for (const c of n.kids) {
    const hit = find(c, id);
    if (hit) return hit;
  }
  return null;
};
export const text = (n) => (n == null ? "" : typeof n !== "object" ? String(n) : n.kids.map(text).join(""));

export const Button = { new: (id) => node().id(id) };
