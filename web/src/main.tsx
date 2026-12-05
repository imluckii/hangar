import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import { SNAPPY, SOFT, guardCssAnimations } from "./lib/motion";
import "./index.css";

guardCssAnimations();
document.documentElement.style.setProperty("--spring-snappy", SNAPPY);
document.documentElement.style.setProperty("--spring-soft", SOFT);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
