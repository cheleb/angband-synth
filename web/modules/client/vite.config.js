import { defineConfig } from "vite";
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

export default defineConfig({
  plugins: [
    sameHostApi,
    scalaJSPlugin({
      // The sbt build lives two folders up (modules/client -> root).
      cwd: "../..",
      // sbt project whose fastLinkJS / fullLinkJS output is imported as "scalajs:main.js".
      projectID: "client",
    }),
  ],
  server: {
    // And where GitHub sends the browser back.
    proxy: { "/api": "http://localhost:8080", "/login/callback": "http://localhost:8080" },
  },
  build: {
    sourcemap: true,
  },
});
