import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource/archivo/400.css";
import "@fontsource/archivo/500.css";
import "@fontsource/archivo/600.css";
import "@fontsource/archivo/700.css";
import "@fontsource/ibm-plex-mono/400.css";
import "@fontsource/ibm-plex-mono/500.css";
import "./index.css";

// Dev-only populated look for design audits: ?fixture serves canned admin
// API data instead of the engine (sessionStorage keeps it across SPA route
// changes). Dead-code-eliminated from prod builds.
if (
  import.meta.env.DEV &&
  (new URLSearchParams(location.search).has("fixture") ||
    sessionStorage.getItem("fixture") === "1")
) {
  await import("./api/fixture");
}

import App from "./App";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
