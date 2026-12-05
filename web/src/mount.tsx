import { lazy, StrictMode, Suspense } from "react";
import { createRoot } from "react-dom/client";

const Panel = lazy(() => import("./App"));

createRoot(document.getElementById("root")!).render(<StrictMode><Suspense><Panel /></Suspense></StrictMode>);
