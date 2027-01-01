import { defineConfig } from "vite";
import { fileURLToPath } from "node:url";
import scalaJSPlugin from "@scala-js/vite-plugin-scalajs";

// In development the page comes from Vite (:5173) and the API from the server (:8080). The browser only calls the
// page's own host, as in production: Vite forwards /api, so the session cookie works and the server needs no CORS.
const sameHostApi = {
  name: "same-host-api",
  apply: "serve",
  transformIndexHtml: () => [
    // Read by zio-tapir-laminar, instead of http://localhost:8080.
    { tag: "script", children: "var DEV_API_URL = window.location.origin;", injectTo: "head-prepend" },
  ],
};

// The terminal is a document of its own (terminal.html), at /terminal/<agent> as our server serves it.
const terminalPage = {
  name: "terminal-page",
  apply: "serve",
  configureServer(server) {
    server.middlewares.use((req, _res, next) => {
      if (req.url.startsWith("/terminal/")) {
        const at = req.url.indexOf("?");
        req.url = "/terminal.html" + (at < 0 ? "" : req.url.slice(at));
      }
      next();
    });
  },
};

export default defineConfig({
  plugins: [
    sameHostApi,
    terminalPage,
    scalaJSPlugin({
      // The sbt build lives two folders up (modules/client -> root).
      cwd: "../..",
      // sbt project whose fastLinkJS / fullLinkJS output is imported as "scalajs:main.js".
      projectID: "client",
    }),
  ],
  server: {
    // And where GitHub sends the browser back.
    // ws: the terminal's WebSocket.
    proxy: {
      "/api": { target: "http://localhost:8080", ws: true },
      "/login/callback": "http://localhost:8080",
      "^/onboard/": "http://localhost:8080", // not /onboardings, a page of the app; the server's own page, with its own policy
    },
  },
  build: {
    sourcemap: true,
    rollupOptions: {
      input: {
        main: fileURLToPath(new URL("index.html", import.meta.url)),
        terminal: fileURLToPath(new URL("terminal.html", import.meta.url)),
      },
    },
  },
});
