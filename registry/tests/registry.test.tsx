import fs from "node:fs";
import path from "node:path";
import * as React from "react";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DriftBanner } from "@/registry/marrow/blocks/drift-banner";
import { OwnerLock } from "@/registry/marrow/blocks/owner-lock";
import { PlaneChip } from "@/registry/marrow/blocks/plane-chip";
import { SecretPill } from "@/registry/marrow/blocks/secret-pill";
import { StatusDot } from "@/registry/marrow/blocks/status-dot";
import { BranchIcon, DriftIcon, ServerIcon } from "@/registry/marrow/icons";
import {
  FiberLcIcon,
  QsfpPortIcon,
  RackUnitIcon,
  Rj45PortIcon,
  SfpPortIcon,
} from "@/registry/marrow/icons/hardware";
import { Checkbox } from "@/registry/marrow/ui/checkbox";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/registry/marrow/ui/collapsible";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/registry/marrow/ui/sheet";
import { Switch } from "@/registry/marrow/ui/switch";
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@/registry/marrow/ui/tabs";

(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;

const REGISTRY_ROOT =
  path.basename(process.cwd()) === "registry"
    ? process.cwd()
    : path.join(process.cwd(), "registry");

const EXPECTED_ITEMS = [
  "marrow-theme",
  "utils",
  "secret-mask",
  "icons",
  "hardware-icons",
  "badge",
  "button",
  "card",
  "checkbox",
  "collapsible",
  "combobox",
  "command",
  "dialog",
  "dropdown-menu",
  "input",
  "input-group",
  "kbd",
  "label",
  "popover",
  "scroll-area",
  "select",
  "separator",
  "sheet",
  "switch",
  "table",
  "tabs",
  "textarea",
  "tooltip",
  "plane-chip",
  "status-dot",
  "secret-pill",
  "owner-lock",
  "drift-banner",
] as const;

let mountedContainer: HTMLDivElement | null = null;
let mountedRoot: Root | null = null;

function render(node: React.ReactElement): HTMLDivElement {
  mountedContainer = document.createElement("div");
  document.body.appendChild(mountedContainer);
  mountedRoot = createRoot(mountedContainer);
  act(() => {
    mountedRoot!.render(node);
  });
  return mountedContainer;
}

afterEach(() => {
  if (mountedRoot) {
    act(() => {
      mountedRoot!.unmount();
    });
    mountedRoot = null;
  }
  if (mountedContainer) {
    mountedContainer.remove();
    mountedContainer = null;
  }
});

function listFilesRecursive(dir: string): string[] {
  const out: string[] = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...listFilesRecursive(full));
    } else if (entry.isFile()) {
      out.push(full);
    }
  }
  return out.sort();
}

describe("Marrow official shadcn base-nova registry", () => {
  it("defines all 13 --marrow-* tokens, official shadcn Zinc vars, Blueprint preset, and zero cyclic variables", () => {
    const tokensCss = fs.readFileSync(
      path.join(REGISTRY_ROOT, "registry/marrow/theme/marrow-tokens.css"),
      "utf8",
    );

    const requiredMarrowTokens = [
      "--marrow-bg-canvas",
      "--marrow-bg-surface",
      "--marrow-fg-primary",
      "--marrow-fg-muted",
      "--marrow-border-default",
      "--marrow-accent",
      "--marrow-status-ok",
      "--marrow-status-drift",
      "--marrow-status-error",
      "--marrow-font-sans",
      "--marrow-font-mono",
      "--marrow-radius-sm",
      "--marrow-radius-md",
    ];
    for (const token of requiredMarrowTokens) {
      expect(tokensCss, `Missing ${token}`).toContain(`${token}:`);
    }

    expect(tokensCss).toContain("--background: #ffffff;");
    expect(tokensCss).toContain("--primary: #18181b;");
    expect(tokensCss).toContain("--radius: 0.625rem;");
    expect(tokensCss).toContain(':root[data-style="blueprint"]');
    expect(tokensCss).toContain("--radius: 0.1875rem;");

    const varDeclRe = /(--[a-z0-9-]+)\s*:\s*([^;]+);/gi;
    let declMatch: RegExpExecArray | null;
    while ((declMatch = varDeclRe.exec(tokensCss)) !== null) {
      const prop = declMatch[1];
      const val = declMatch[2];
      if (!prop || !val) {
        continue;
      }
      expect(
        val.includes(`var(${prop})`) || val.includes(`var(${prop},`),
        `Cyclic CSS variable self-reference found: ${prop}: ${val.trim()}`,
      ).toBe(false);
    }
  });

  it("emits valid flattened shadcn registry JSON artifacts in public/r/", () => {
    const catalogPath = path.join(REGISTRY_ROOT, "public/r/registry.json");
    expect(fs.existsSync(catalogPath)).toBe(true);

    const catalog = JSON.parse(fs.readFileSync(catalogPath, "utf8")) as {
      name: string;
      include?: unknown;
      items: Array<{ name: string; type: string }>;
    };

    expect(catalog.name).toBe("marrow");
    expect(catalog.include).toBeUndefined();
    expect(catalog.items.map((i) => i.name).sort()).toEqual(
      [...EXPECTED_ITEMS].sort(),
    );

    for (const itemName of EXPECTED_ITEMS) {
      const itemPath = path.join(REGISTRY_ROOT, `public/r/${itemName}.json`);
      expect(fs.existsSync(itemPath), `Missing ${itemPath}`).toBe(true);
      const item = JSON.parse(fs.readFileSync(itemPath, "utf8")) as {
        name: string;
        files?: Array<{ content?: string }>;
      };
      expect(item.name).toBe(itemName);
      expect(Array.isArray(item.files) && item.files.length > 0).toBe(true);
      for (const file of item.files ?? []) {
        expect((file.content ?? "").trim().length).toBeGreaterThan(0);
      }
    }
  });

  it("renders Marrow blocks and masks secret_ref URIs safely", () => {
    const onAdopt = vi.fn();
    const container = render(
      <>
        <SecretPill label="bgp_md5" value="vault://kv/prod/bgp/md5-key" />
        <SecretPill value="super-secret-plaintext" />
        <PlaneChip plane="intended" />
        <PlaneChip plane="observed" />
        <OwnerLock principalId="rcn_cfg-generator" />
        <StatusDot status="ok" label="In sync" />
        <DriftBanner branchName="b/agent-42" count={2} onAdopt={onAdopt} />
      </>,
    );

    const text = container.textContent ?? "";
    expect(text).toContain("vault://\u2026/md5-key");
    expect(text).not.toContain("/kv/prod/bgp/");
    expect(text).toContain("[REDACTED_SECRET_REF]");
    expect(text).not.toContain("super-secret-plaintext");
    expect(text).toContain("Intended");
    expect(text).toContain("Observed \u00b7 untrusted");
    expect(text).toContain("Owner: rcn_cfg-generator");
    expect(text).toContain("2 open Drift records exist on b/agent-42.");

    const adoptBtn = Array.from(container.querySelectorAll("button")).find(
      (btn) => btn.textContent?.includes("Adopt Observed into Branch"),
    );
    expect(adoptBtn).toBeDefined();
    act(() => {
      adoptBtn!.click();
    });
    expect(onAdopt).toHaveBeenCalledTimes(1);
  });

  it("renders Tabler icons and hardware glyphs with 1.5px stroke and zero lucide/framer-motion imports", () => {
    const container = render(
      <>
        <BranchIcon size="sm" />
        <DriftIcon size="md" />
        <ServerIcon size="xs" />
        <Rj45PortIcon size="md" />
        <SfpPortIcon size="md" />
        <QsfpPortIcon size="md" />
        <FiberLcIcon size="md" />
        <RackUnitIcon size="md" />
      </>,
    );

    const svgs = Array.from(container.querySelectorAll("svg"));
    expect(svgs).toHaveLength(8);
    for (const svg of svgs) {
      expect(svg.getAttribute("stroke-width")).toBe("1.5");
    }

    const files = listFilesRecursive(path.join(REGISTRY_ROOT, "registry"));
    for (const file of files) {
      const content = fs.readFileSync(file, "utf8");
      expect(content.includes("lucide-react")).toBe(false);
      expect(content.includes("framer-motion")).toBe(false);
    }
  });

  it("supports interactive official shadcn Tabs, Checkbox, Switch, Collapsible, and Sheet", () => {
    const container = render(
      <div>
        <Tabs defaultValue="intended">
          <TabsList>
            <TabsTrigger value="intended">Intended Tab</TabsTrigger>
            <TabsTrigger value="observed">Observed Tab</TabsTrigger>
          </TabsList>
          <TabsContent value="intended">Intended Body</TabsContent>
          <TabsContent value="observed">Observed Body</TabsContent>
        </Tabs>
        <Checkbox defaultChecked={false} aria-label="Adopt" />
        <Switch defaultChecked={false} aria-label="Admin" />
        <Collapsible>
          <CollapsibleTrigger>BGP Peer</CollapsibleTrigger>
          <CollapsibleContent>remote-as 65100</CollapsibleContent>
        </Collapsible>
        <Sheet>
          <SheetTrigger>Inspect</SheetTrigger>
          <SheetContent>
            <SheetHeader>
              <SheetTitle>Entity Sheet</SheetTitle>
            </SheetHeader>
          </SheetContent>
        </Sheet>
      </div>,
    );

    const obsTab = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent === "Observed Tab",
    );
    act(() => {
      obsTab!.click();
    });
    expect(container.textContent).toContain("Observed Body");

    const checkbox = container.querySelector('[data-slot="checkbox"]') as HTMLElement;
    act(() => {
      checkbox.click();
    });
    expect(checkbox.getAttribute("aria-checked")).toBe("true");

    const toggle = container.querySelector('[data-slot="switch"]') as HTMLElement;
    act(() => {
      toggle.click();
    });
    expect(toggle.getAttribute("aria-checked")).toBe("true");

    const collTrigger = container.querySelector(
      '[data-slot="collapsible-trigger"]',
    ) as HTMLButtonElement;
    act(() => {
      collTrigger.click();
    });
    expect(container.textContent).toContain("remote-as 65100");

    const sheetTrigger = container.querySelector(
      '[data-slot="sheet-trigger"]',
    ) as HTMLButtonElement;
    act(() => {
      sheetTrigger.click();
    });
    expect(document.body.textContent).toContain("Entity Sheet");
  });

  it("contains zero GOV-11 banned words in registry sources and preview app", () => {
    const bannedParts = [
      "man" + "ager",
      "orchestr" + "ator",
      "sub" + "strate",
      "fab" + "ric",
      "fac" + "ade",
      "bro" + "ker",
      "coordin" + "ator",
      "holis" + "tic",
      "polymor" + "phic",
      "seam" + "less",
      "synergis" + "tic",
    ];
    const bannedRe = new RegExp(`(${bannedParts.join("|")})`, "i");
    const files = [
      ...listFilesRecursive(path.join(REGISTRY_ROOT, "registry")),
      ...listFilesRecursive(path.join(REGISTRY_ROOT, "src")),
    ];
    for (const file of files) {
      const content = fs.readFileSync(file, "utf8");
      const match = bannedRe.exec(content);
      expect(match, `Banned term "${match?.[0] ?? ""}" in ${file}`).toBeNull();
    }
  });
});
