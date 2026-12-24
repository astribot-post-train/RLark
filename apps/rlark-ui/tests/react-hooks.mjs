import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import ts from "typescript";

// A file of src as a module. modules answers each import by its specifier; one it does not name is an empty module
// (styles, icons, child components that are not drawn).
export function loadModule(path, modules, globals = {}) {
  const exports = {};
  const source = readFileSync(new URL(`../src/astribot/${path}`, import.meta.url), "utf8");
  runInNewContext(ts.transpileModule(source, { compilerOptions: {
    target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX,
  } }).outputText, {
    exports, AbortController, console, ...globals,
    require(name) {
      if (name === "react/jsx-runtime") return { jsx: (type, props) => ({ type, props }), jsxs: (type, props) => ({ type, props }) };
      return modules[name] ?? {};
    },
  });
  return exports;
}

// Runs a hook or a component of src outside a browser: its state, its effects and what it returns. modules are its
// imports, as for loadModule; a function of the hooks returns them when an import uses hooks too.
export function mountHook(path, modules, call, globals = {}) {
  const slots = [];
  let index = 0;
  let queued = false;
  let current;
  const slot = (create) => (slots[index] ??= create(), slots[index++]);
  const changed = (before, after) => !before || !after || after.some((value, at) => !Object.is(value, before[at]));
  const effects = [];
  const memo = (create, deps) => {
    const own = slot(() => ({}));
    if (changed(own.deps, deps)) Object.assign(own, { value: create(), deps });
    return own.value;
  };
  const react = {
    useState: (initial) => {
      const own = slot(() => {
        const state = { value: typeof initial === "function" ? initial() : initial };
        state.set = (next) => {
          const value = typeof next === "function" ? next(state.value) : next;
          if (Object.is(value, state.value)) return;
          state.value = value;
          if (!queued) { queued = true; queueMicrotask(render); }
        };
        return state;
      });
      return [own.value, own.set];
    },
    useRef: (initial) => slot(() => ({ current: initial })),
    useMemo: memo,
    useCallback: (callback, deps) => memo(() => callback, deps),
    useEffect: (effect, deps) => effects.push({ own: slot(() => ({})), effect, deps }),
  };
  const exports = loadModule(path, { react, ...(typeof modules === "function" ? modules(react) : modules) }, globals);
  function render() {
    queued = false;
    index = 0;
    current = call(exports);
    for (const { own, effect, deps } of effects.splice(0)) {
      if (!changed(own.deps, deps)) continue;
      own.cleanup?.();
      own.deps = deps;
      own.cleanup = effect();
    }
  }
  render();
  return { get current() { return current; }, render };
}

// Lets the promises and the renders they cause finish.
export const settled = async () => {
  for (let turn = 0; turn < 5; turn++) await new Promise((resolve) => setImmediate(resolve));
};

// lib/pollSerially.ts over the timers of a fakeWindow, and over a document where it follows the tab.
export const pollingOn = ({ window: { setTimeout, clearTimeout } }, document) =>
  loadModule("lib/pollSerially.ts", {}, { document, setTimeout, clearTimeout });

// Session storage and timers a test runs by hand.
export function fakeWindow() {
  const stored = new Map();
  const timers = new Map();
  let id = 0;
  const add = (callback) => (timers.set(++id, callback), id);
  const remove = (timer) => timers.delete(timer);
  const sessionStorage = { getItem: (key) => stored.get(key) ?? null, setItem: (key, value) => stored.set(key, value) };
  return { timers, sessionStorage, window: { sessionStorage, setTimeout: add, clearTimeout: remove, setInterval: add, clearInterval: remove } };
}
