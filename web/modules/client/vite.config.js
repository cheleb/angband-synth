import { defineConfig } from "vite";
import scalaJSPlugin from "@scala-js/vite-plugin-scalajs";

export default defineConfig({
  plugins: [
    scalaJSPlugin({
      // The sbt build lives two folders up (modules/client -> root).
      cwd: "../..",
      // sbt project whose fastLinkJS / fullLinkJS output is imported as "scalajs:main.js".
      projectID: "client",
    }),
  ],
  build: {
    sourcemap: true,
  },
});
