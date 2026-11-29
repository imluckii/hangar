import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import { guardCssAnimations } from "./lib/motion";
import "./index.css";

guardCssAnimations();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
