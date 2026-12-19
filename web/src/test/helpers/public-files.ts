// Readers for committed web/ files (public/, index.html, generated styles,
// app source) that the drift, manifest and contract suites check without a
// browser. Paths are resolved from the vitest cwd, the web/ project root.
import { readFileSync, readdirSync } from "node:fs";
import { resolve } from "node:path";

/** Absolute path of a file given relative to web/. */
export const resolveWeb = (relPath: string) => resolve(process.cwd(), relPath);

/** A web/-relative text file's contents. */
export const readWebFile = (relPath: string) =>
  readFileSync(resolveWeb(relPath), "utf8");

/**
 * Every .ts/.tsx file under src/ outside src/test, as its src/-relative name
 * and text. The generated routeTree.gen.ts is left out unless `withRouteTree`.
 */
export function appSourceFiles({ withRouteTree = false } = {}) {
  const srcDir = resolveWeb("src");
  return readdirSync(srcDir, { recursive: true, withFileTypes: true })
    .filter(entry => entry.isFile() && /\.tsx?$/.test(entry.name))
    .map(entry => resolve(entry.parentPath, entry.name))
    .filter(path => !path.startsWith(resolve(srcDir, "test")))
    .filter(path => withRouteTree || path !== resolve(srcDir, "routeTree.gen.ts"))
    .map(path => ({ name: path.slice(srcDir.length + 1), source: readFileSync(path, "utf8") }));
}

/**
 * The width and height of the PNG stream starting at `offset`: the first two
 * IHDR fields, big-endian right after the 8-byte signature and the chunk's
 * length and type.
 */
export function pngDimensions(bytes: Buffer, offset = 0) {
  return {
    width: bytes.readUInt32BE(offset + 16),
    height: bytes.readUInt32BE(offset + 20),
  };
}
