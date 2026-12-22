import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const changed = (before, after) => !before || !after || after.some((value, index) => !Object.is(value, before[index]));

// React's hooks without a page: render() runs a component or hook until its state settles and gives what it returned.
export function hookRuntime() {
  let cells = [], at = 0, dirty = false, effects = [];
  const cell = (make) => (cells[at++] ??= make());
  const memo = (make, deps) => {
    const kept = cell(() => ({}));
    if (changed(kept.deps, deps)) Object.assign(kept, { value: make(), deps });
    return kept.value;
  };
  const react = {
    useState(initial) {
      const state = cell(() => ({ value: typeof initial === "function" ? initial() : initial }));
      state.set ??= (next) => {
        const value = typeof next === "function" ? next(state.value) : next;
        if (!Object.is(value, state.value)) dirty = true;
        state.value = value;
      };
      return [state.value, state.set];
    },
    useRef: (current) => cell(() => ({ current })),
    useId: () => "id",
    useMemo: memo,
    useCallback: (callback, deps) => memo(() => callback, deps),
    useEffect(run, deps) {
      const kept = cell(() => ({}));
      if (changed(kept.deps, deps)) effects.push(run);
      kept.deps = deps;
    },
  };
  const render = (body) => {
    let result;
    do {
      at = 0;
      dirty = false;
      effects = [];
      result = body();
      effects.forEach((run) => run());
    } while (dirty);
    return result;
  };
  return { react, render };
}

const element = (type, props) => ({ type, props });
export const jsxRuntime = { jsx: element, jsxs: element, Fragment: "fragment" };

// Every element under tree for which match holds; a component is not rendered, only its props are seen.
export function findAll(tree, match) {
  if (Array.isArray(tree)) return tree.flatMap((child) => findAll(child, match));
  if (!tree?.props) return [];
  return [...(match(tree) ? [tree] : []), ...findAll(tree.props.children, match)];
}

// The tree with its function components rendered, for a page split into parts that keep no state of their own.
export function withParts(tree) {
  if (Array.isArray(tree)) return tree.map(withParts);
  if (!tree?.props) return tree;
  if (typeof tree.type === "function") return withParts(tree.type(tree.props));
  return { ...tree, props: { ...tree.props, children: withParts(tree.props.children) } };
}

// A page's module with the given modules in place of its imports. One not given is a set of components by name.
export function loadPage(file, modules, globals = {}) {
  const { outputText } = ts.transpileModule(readFileSync(new URL(`../../src/astribot/pages/${file}`, import.meta.url), "utf8"), {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  });
  const exports = {};
  const named = new Proxy({}, { get: (_, name) => name });
  runInNewContext(outputText, {
    exports, AbortController, structuredClone, window: { setInterval() {}, clearInterval() {} },
    require: (name) => modules[name] ?? named, ...globals,
  });
  assert.ok(Object.keys(exports).length);
  return exports;
}

export const settle = () => new Promise((resolve) => setImmediate(resolve));
