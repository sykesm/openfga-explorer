// Types for the vendored browser libraries (static/vendor), which load as
// classic scripts and set globals. Only what the modules use, loosely typed:
// the checker (jsconfig.json) is for our code, not theirs.
declare const htmx: {
  ajax(verb: string, url: string, opts: object): Promise<void>;
  trigger(elt: Element | string, event: string, detail?: object): void;
  process(elt: Element): void;
  [k: string]: any;
};
declare function cytoscape(opts: object): any;
declare namespace cytoscape {
  function use(ext: unknown): void;
}
declare const cytoscapeDagre: unknown;
// main.js registers the dagre layout only when both scripts loaded.
interface Window {
  cytoscape?: typeof cytoscape;
  cytoscapeDagre?: unknown;
}
