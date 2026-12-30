import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  server: {
    // The API is proxied so the browser makes same-origin requests and we do not
    // depend on CORS in development.
    proxy: {
      "/api": { target: process.env.API_URL ?? "http://localhost:8080", changeOrigin: true },
      // The payment provider is a third party: the browser talks to it directly,
      // the way a real checkout would, so it is proxied too.
      "/mockpay": {
        target: process.env.MOCKPAY_URL ?? "http://localhost:8081",
        changeOrigin: true,
        rewrite: (path) => path.replace(/^\/mockpay/, ""),
      },
    },
  },
});
