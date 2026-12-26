import { readdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { brotliCompress } from "node:zlib";
import type { Plugin, Rolldown } from "vite";

/**
 * A `.br` beside each text file, which the Go server prefers over its own gzip
 * (static_handler.go): Go's standard library cannot write brotli.
 */
export function precompress(): Plugin {
  const brotli = promisify(brotliCompress);
  let outDir = "";
  return {
    name: "igloo:precompress",
    apply: "build",
    configResolved(config) {
      outDir = resolve(config.root, config.build.outDir);
    },
    async closeBundle() {
      const files = await readdir(outDir, { recursive: true });
      const text = files.filter(file => /\.(js|css|html|svg|webmanifest)$/.test(file));
      await Promise.all(
        text.map(async file => {
          const path = join(outDir, file);
          // Node's defaults: quality 11, a 4 MB window.
          await writeFile(`${path}.br`, await brotli(await readFile(path)));
        }),
      );
    },
  };
}

// The router waits for both before it shows a page.
const ROUTE_COMPONENT = /\/src\/routes\/(.+)\.tsx\?tsr-split=(?:component|pendingComponent)$/;

/** `_auth/_session/movies/$id/index` → `^/movies/[^/]+$`. */
export function routePattern(file: string): string {
  const segments = file.split(/[/.]/);
  const isLayout = segments.at(-1) === "route";
  const path = segments
    .filter(segment => !segment.startsWith("_") && segment !== "index" && segment !== "route")
    .map(segment => (segment.startsWith("$") ? "[^/]+" : segment))
    .join("/");
  if (isLayout) return path ? `^/${path}(/|$)` : "^/(?!login$)";
  return `^/${path}$`;
}

/**
 * Lists each page's scripts in the document, so they download beside the entry
 * script. Without it the browser learns of them only once the app has started
 * and the server has answered the session check. Only the HTTP cache is
 * warmed: a file that fails to load here is asked for again by the router.
 */
export function preloadRouteScripts(): Plugin {
  return {
    name: "igloo:preload-route-scripts",
    apply: "build",
    enforce: "post",
    transformIndexHtml: {
      order: "post",
      handler(html, { bundle }) {
        if (!bundle) return html;
        const chunks = Object.values(bundle).filter(output => output.type === "chunk");
        const byName = new Map(chunks.map(chunk => [chunk.fileName, chunk]));
        const closure = (chunk: Rolldown.OutputChunk, seen = new Set<string>()) => {
          if (seen.has(chunk.fileName)) return seen;
          seen.add(chunk.fileName);
          for (const file of chunk.imports) {
            const imported = byName.get(file);
            if (imported) closure(imported, seen);
          }
          return seen;
        };

        const entry = new Set(
          chunks.filter(chunk => chunk.isEntry).flatMap(chunk => [...closure(chunk)]),
        );
        const files: string[] = [];
        const routes: [string, number[]][] = [];
        for (const chunk of chunks) {
          for (const id of chunk.moduleIds) {
            const file = ROUTE_COMPONENT.exec(id)?.[1];
            // Not the catch-all: its pattern would match every page.
            if (!file || file.endsWith("/$") || file === "gallery") continue;
            const needed = [...closure(chunk)].filter(name => !entry.has(name));
            routes.push([
              routePattern(file),
              needed.map(name => {
                const known = files.indexOf(name);
                return known === -1 ? files.push(name) - 1 : known;
              }),
            ]);
          }
        }

        // The names without "assets/" and ".js", which all of them share.
        const names = files.map(name => name.slice("assets/".length, -".js".length));
        const script =
          `(function(f,r){var p=location.pathname.replace(/\\/+$/,"")||"/",s={};` +
          `r.forEach(function(x){if(new RegExp(x[0],"i").test(p))x[1].forEach(function(i){` +
          `if(s[i])return;s[i]=1;var l=document.createElement("link");l.rel="preload";` +
          `l.as="script";l.crossOrigin="";l.href="/assets/"+f[i]+".js";document.head.append(l)})})` +
          `})(${JSON.stringify(names)},${JSON.stringify(routes)})`;
        // Ahead of the stylesheet, which would hold an inline script back.
        return html.replace(/<(?=script type="module")/, () => `<script>${script}</script>\n  <`);
      },
    },
  };
}
