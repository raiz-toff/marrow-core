import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./tailwind.css";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AppShell } from "./shell/AppShell";

const rootElement = document.getElementById("root");
if (rootElement === null) {
  throw new Error("Root mount element #root is missing from index.html.");
}

createRoot(rootElement).render(
  <StrictMode>
    <TooltipProvider>
      <AppShell />
    </TooltipProvider>
  </StrictMode>,
);
