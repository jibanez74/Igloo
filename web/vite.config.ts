import { defineConfig } from "vitest/config";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { tanstackRouter } from "@tanstack/router-plugin/vite";
import { fileURLToPath, URL } from "node:url";
import { visualizer } from "rollup-plugin-visualizer";
import { precompress, preloadRouteScripts } from "./scripts/vite-plugins.ts";

export default defineConfig(({ mode }) => {
  const shouldAnalyze = mode === "analyze";

  return {
    server: {
      port: 3000,
      open: true,

      proxy: {
        "/api": {
          // E2E_MOCK_API_PORT lets the Playwright run put the mock API on a
          // free port; plain `bun run dev` keeps talking to the Go server.
          target: `http://127.0.0.1:${process.env.E2E_MOCK_API_PORT ?? "8080"}`,
          changeOrigin: true,
          // The watch-room socket lives under /api too. `vite preview`
          // inherits this proxy, so the production e2e build reaches it.
          ws: true,
        },
      },
    },

    resolve: {
      alias: {
        "@": fileURLToPath(new URL("./src", import.meta.url)),
      },
    },

    build: {
      // No target: Vite's default (baseline-widely-available) emits the same
      // JS as esnext did, and Lightning CSS keeps -webkit-backdrop-filter,
      // without which backdrop-blur does nothing on Safari before 18.
      modulePreload: {
        polyfill: false,
      },
      reportCompressedSize: true,
      rolldownOptions: {
        plugins: shouldAnalyze
          ? [
              visualizer({
                filename: "dist/bundle-analysis.html",
                template: "treemap",
                gzipSize: true,
                brotliSize: true,
                open: false,
              }),
            ]
          : undefined,
        output: {
          // The first group's name() picks the chunk: what Rolldown turns the
          // deprecated manualChunks function into. Only the libraries every
          // page loads get a stable vendor chunk. Radix and lucide get none of
          // their own: that put all of Radix and every icon into the entry,
          // /login included.
          //
          // The second gathers what six or more entries (the lazy ones
          // count) import, with its dependencies. Left apart, a library page
          // needed about 100 small files, fetched about six at a time over
          // HTTP/1.1, before it could ask for its first picture. A lower
          // count adds more to /login; a higher one brings the files back.
          codeSplitting: {
            groups: [
              {
                debugName: "vendor",
                name(id) {
                  if (!/[\\/]node_modules[\\/]/.test(id)) {
                    return null;
                  }

                  if (/[\\/]node_modules[\\/](react|react-dom)[\\/]/.test(id)) {
                    return "vendor-react";
                  }
                  if (/[\\/]node_modules[\\/]@tanstack[\\/](react-router|router)[\\/]/.test(id)) {
                    return "vendor-router";
                  }
                  if (/[\\/]node_modules[\\/]@tanstack[\\/](react-query|query)[\\/]/.test(id)) {
                    return "vendor-query";
                  }
                  return null;
                },
              },
              { name: "shared", minShareCount: 6 },
            ],
          },
        },
      },
    },

    test: {
      environment: "jsdom",
      setupFiles: "./src/test/setup.ts",
      include: ["src/test/**/*.test.{ts,tsx}"],
      // Full-router-load route tests (movies/movie-details/home) can exceed the
      // 5s vitest default under parallel-suite load and cold module import.
      // On a machine already busy with other work (load average 12-20) they
      // took over 15s, so the headroom is generous; it only lengthens failing
      // runs.
      testTimeout: 30000,
      // Undo spies and stubbed globals between tests so no suite can leak setup
      // into the next. Individual files therefore need no restore hooks.
      restoreMocks: true,
      unstubGlobals: true,
      // Node 25+ defines its own localStorage global. Without
      // --localstorage-file it evaluates to undefined (with an
      // ExperimentalWarning) and hides jsdom's, so turn Web Storage off in the
      // workers. Node 26 names the flag --webstorage (has() lists only the
      // positive form). Node 22.4+ knows --no-experimental-webstorage, a
      // no-op before 25 since Web Storage is off there by default; Node
      // before 22.4 has neither flag.
      execArgv: process.allowedNodeEnvironmentFlags.has("--webstorage")
        ? ["--no-webstorage"]
        : process.allowedNodeEnvironmentFlags.has(
              "--no-experimental-webstorage",
            )
          ? ["--no-experimental-webstorage"]
          : [],
      coverage: {
        provider: "v8",
        reporter: ["text", "json-summary", "html"],
        reportsDirectory: "./coverage",
        include: ["src/**/*.{ts,tsx}"],
        exclude: [
          "src/test/**",
          "src/routeTree.gen.ts",
          "src/types/openapi.gen.ts",
          "src/main.tsx",
          "src/**/*.d.ts",
        ],
        // Just under the suite's numbers on 2027-01-01 (Vitest 5), so a change that
        // drops coverage fails CI instead of slipping in.
        thresholds: { lines: 97, statements: 97, functions: 92, branches: 90 },
      },
    },

    plugins: [
      tailwindcss(),
      tanstackRouter({
        target: "react",
        autoCodeSplitting: true,
        // The plugin keeps pendingComponent in the route file by default,
        // which put every detail skeleton in the entry chunk. Split, the
        // router preloads it together with the route's component, but does
        // not wait for it before it shows the pending view. A script still on
        // its way then suspends, which React's development build can report
        // as an error.
        codeSplittingOptions: {
          defaultBehavior: [
            ["component"],
            ["pendingComponent"],
            ["errorComponent"],
            ["notFoundComponent"],
          ],
        },
        routesDirectory: "./src/routes",
        generatedRouteTree: "./src/routeTree.gen.ts",
      }),

      // The React Compiler runs natively (oxc-transform-react, pinned to the
      // plugin's peer range): Babel took over 80% of the build. A Babel
      // fallback (@rolldown/plugin-babel + reactCompilerPreset) must stay on
      // @babel/core 7; Babel 8 compiled 66 fewer components here.
      react({ compiler: true }),
      preloadRouteScripts(),
      precompress(),
    ],
  };
    });
