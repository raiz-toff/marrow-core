import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles/layers.css";
import "./styles/tokens.css";
import "./styles/primitives.css";
import "./styles/shell.css";
import "./styles/views.css";
import "./styles/extensions.css";
import { AppShell } from "./shell/AppShell";

const rootElement = document.getElementById("root");
if (rootElement === null) {
  throw new Error("Root mount element #root is missing from index.html.");
}

createRoot(rootElement).render(
  <StrictMode>
    <AppShell />
  </StrictMode>,
);
