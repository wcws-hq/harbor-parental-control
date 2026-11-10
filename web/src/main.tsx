import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles/tokens.css";
import "./styles/base.css";
import "./styles/ui.css";
import "./styles/shell.css";
import "./styles/features.css";
import { App } from "./App";
import { registerServiceWorker } from "./lib/sw";
import { initTheme } from "./lib/theme";

initTheme();
registerServiceWorker();

const root = document.getElementById("root");
if (!root) throw new Error("missing #root");
createRoot(root).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
