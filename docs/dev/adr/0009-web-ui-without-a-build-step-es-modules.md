# 0009 Web UI without a build step: ES modules

Status: accepted (owner decision E7 option b, 2026-12-02). Scenario: UI-R11.

## Context

The UI was ten classic scripts sharing one global scope, and a Go test checked their order by string position in
`index.html`. Tests reached functions through globals. The web UI review (A3, E7) named the options:

- **a. Keep globals.** Nothing to change; the order stays an implicit contract and nothing can be imported by a test.
- **b. ES modules, no build step.** `<script type="module">` with explicit imports; the browser resolves the graph.
- **c. A bundler.** Tree-shaking and TypeScript, but `go build` alone no longer produces the UI.

## Decision

Option b. `index.html` loads `app.js` as a module and each file imports what it uses.

- Cyclic imports between `app.js` and the views are fine as long as nothing runs at load time that needs an exported
  `const` of a module still being evaluated; hoisted functions are safe, so such code stays inside functions.
- Cross-module state is read through live bindings (`export let`); only the owning module assigns, via a setter.
- No `package.json` with `"type": "module"` ships in the web folder. Node 22 loads the `.js` files with `import()`
  from the CommonJS tests; browser tests call module functions with `import()` in the page, since the CSP forbids eval.
- CSS cannot read JS constants in a media query, so a test checks `style.css` against the named breakpoints and the
  lane head height.

## Consequences

- The script-order Go test is gone; a missing import is a load error the browser tests catch.
- Module scripts are deferred and CORS-mode; the embedded server already sends the right MIME types.
