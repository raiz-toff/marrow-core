import * as React from "react";
import { DriftBanner } from "@/registry/marrow/blocks/drift-banner";
import { OwnerLock } from "@/registry/marrow/blocks/owner-lock";
import { PlaneChip } from "@/registry/marrow/blocks/plane-chip";
import { SecretPill } from "@/registry/marrow/blocks/secret-pill";
import { StatusDot } from "@/registry/marrow/blocks/status-dot";
import {
  AlertIcon,
  BranchIcon,
  CableIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CloseIcon,
  CopyIcon,
  DriftIcon,
  EyeOffIcon,
  LockIcon,
  NetworkIcon,
  PlugIcon,
  SearchIcon,
  ServerIcon,
  SlidersIcon,
} from "@/registry/marrow/icons";
import {
  FiberLcIcon,
  QsfpPortIcon,
  RackUnitIcon,
  Rj45PortIcon,
  SfpPortIcon,
} from "@/registry/marrow/icons/hardware";
import { Badge } from "@/registry/marrow/ui/badge";
import { Button } from "@/registry/marrow/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/registry/marrow/ui/card";
import { Checkbox } from "@/registry/marrow/ui/checkbox";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/registry/marrow/ui/collapsible";
import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
} from "@/registry/marrow/ui/combobox";
import {
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandShortcut,
} from "@/registry/marrow/ui/command";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/registry/marrow/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@/registry/marrow/ui/dropdown-menu";
import { Input } from "@/registry/marrow/ui/input";
import { Kbd } from "@/registry/marrow/ui/kbd";
import { Label } from "@/registry/marrow/ui/label";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "@/registry/marrow/ui/popover";
import { ScrollArea } from "@/registry/marrow/ui/scroll-area";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/registry/marrow/ui/select";
import { Separator } from "@/registry/marrow/ui/separator";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/registry/marrow/ui/sheet";
import { Switch } from "@/registry/marrow/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/registry/marrow/ui/table";
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@/registry/marrow/ui/tabs";
import { Textarea } from "@/registry/marrow/ui/textarea";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/registry/marrow/ui/tooltip";

interface DemoEntity {
  id: string;
  slug: string;
  kind: string;
  plane: "intended" | "observed";
  status: "ok" | "drift" | "error";
  statusLabel: string;
  snapshot: string;
}

const DEMO_ENTITIES: DemoEntity[] = [
  {
    id: "ent_01940b12-89ff-7000-8000-000000000001",
    slug: "tor-leaf-01",
    kind: "net.core.Device",
    plane: "intended",
    status: "ok",
    statusLabel: "In sync",
    snapshot: "42@7",
  },
  {
    id: "ent_01940b12-89ff-7000-8000-000000000002",
    slug: "tor-leaf-02",
    kind: "net.core.Device",
    plane: "observed",
    status: "drift",
    statusLabel: "Drift",
    snapshot: "42@7",
  },
  {
    id: "ent_01940b12-89ff-7000-8000-000000000003",
    slug: "prefix-10-40-0-0-24",
    kind: "net.ipam.Prefix",
    plane: "intended",
    status: "error",
    statusLabel: "CONSTRAINT_VIOLATION",
    snapshot: "42@7",
  },
];

const ENTITY_REF_OPTIONS = [
  "tor-leaf-01",
  "tor-leaf-02",
  "spine-01",
  "spine-02",
  "border-gw-01",
];

const DEMO_LOG_LINES = [
  "03:05:01Z  snapshot 42@7  validated net.core.Device (148 rows)",
  "03:05:02Z  snapshot 42@7  drift detected on tor-leaf-02.mtu (9000 != 9216)",
  "03:05:02Z  snapshot 42@7  constraint prefix_containment passed",
  "03:05:03Z  snapshot 42@7  outbox event queued (seq 912)",
  "03:05:04Z  snapshot 42@7  reconciler rcn_netbox-sync acknowledged",
  "03:05:05Z  snapshot 42@7  check arista-eos-syntax-check passed",
  "03:05:06Z  snapshot 42@7  waiting for proposal approval on b/agent-42",
];

const SEMANTIC_ICONS = [
  { name: "Branch", Icon: BranchIcon },
  { name: "Drift", Icon: DriftIcon },
  { name: "Check", Icon: CheckIcon },
  { name: "Alert", Icon: AlertIcon },
  { name: "Lock", Icon: LockIcon },
  { name: "Search", Icon: SearchIcon },
  { name: "Close", Icon: CloseIcon },
  { name: "Server", Icon: ServerIcon },
  { name: "Network", Icon: NetworkIcon },
  { name: "Cable", Icon: CableIcon },
  { name: "Plug", Icon: PlugIcon },
  { name: "Copy", Icon: CopyIcon },
  { name: "Right", Icon: ChevronRightIcon },
  { name: "Down", Icon: ChevronDownIcon },
  { name: "Sliders", Icon: SlidersIcon },
  { name: "Hidden", Icon: EyeOffIcon },
] as const;

const HARDWARE_ICONS = [
  { name: "RJ45", Icon: Rj45PortIcon },
  { name: "SFP+", Icon: SfpPortIcon },
  { name: "QSFP28", Icon: QsfpPortIcon },
  { name: "LC Fiber", Icon: FiberLcIcon },
  { name: "1U Rack", Icon: RackUnitIcon },
] as const;

const NAV_GROUPS = [
  {
    title: "Foundation",
    items: [
      { id: "overview", label: "Overview" },
      { id: "icons", label: "Icons & Hardware" },
    ],
  },
  {
    title: "Primitives",
    items: [
      { id: "buttons", label: "Buttons & Badges" },
      { id: "inputs", label: "Inputs & Forms" },
      { id: "tabs", label: "Tabs & Collapsible" },
      { id: "overlays", label: "Overlays & Menus" },
      { id: "table", label: "Data Table" },
    ],
  },
  {
    title: "Marrow",
    items: [{ id: "blocks", label: "Domain Blocks" }],
  },
] as const;

function InstallChip({ cmd }: { cmd: string }): React.JSX.Element {
  const [copied, setCopied] = React.useState(false);

  function handleCopy(): void {
    navigator.clipboard?.writeText(cmd).catch(() => {});
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1200);
  }

  return (
    <button
      type="button"
      onClick={handleCopy}
      className="inline-flex h-7 items-center gap-2 rounded-md border border-border bg-muted/50 px-2.5 font-mono text-[11px] text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
    >
      <span>{cmd}</span>
      {copied ? <CheckIcon size="xs" /> : <CopyIcon size="xs" />}
    </button>
  );
}

function PreviewSection({
  id,
  title,
  description,
  install,
  children,
}: {
  id: string;
  title: string;
  description: string;
  install: string;
  children: React.ReactNode;
}): React.JSX.Element {
  return (
    <section id={id} className="scroll-mt-20 space-y-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold tracking-tight text-foreground">
            {title}
          </h2>
          <p className="text-sm text-muted-foreground">{description}</p>
        </div>
        <InstallChip cmd={install} />
      </div>
      <div className="rounded-xl border border-border bg-card p-6">
        {children}
      </div>
    </section>
  );
}

export function App(): React.JSX.Element {
  const [dark, setDark] = React.useState(false);
  const [stylePreset, setStylePreset] = React.useState<"modern" | "blueprint">(
    "modern",
  );
  const [commandOpen, setCommandOpen] = React.useState(false);
  const [lastAction, setLastAction] = React.useState("Ready");
  const [exportFormat, setExportFormat] = React.useState<string>("yaml");
  const [selectedRef, setSelectedRef] = React.useState<string | null>(
    "tor-leaf-01",
  );
  const [adoptChecked, setAdoptChecked] = React.useState(true);
  const [adminUp, setAdminUp] = React.useState(true);

  React.useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.dataset.theme = dark ? "dark" : "light";
  }, [dark]);

  React.useEffect(() => {
    if (stylePreset === "blueprint") {
      document.documentElement.dataset.style = "blueprint";
    } else {
      delete document.documentElement.dataset.style;
    }
  }, [stylePreset]);

  React.useEffect(() => {
    function onKeyDown(event: KeyboardEvent): void {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setCommandOpen((open) => !open);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  return (
    <TooltipProvider>
      <div className="min-h-screen bg-background text-foreground">
        <header className="sticky top-0 z-30 border-b border-border bg-background/95">
          <div className="mx-auto flex h-14 max-w-7xl items-center justify-between gap-4 px-6">
            <div className="flex items-center gap-3">
              <span className="inline-flex size-6 items-center justify-center rounded-md bg-primary text-xs font-semibold text-primary-foreground">
                M
              </span>
              <span className="text-sm font-semibold tracking-tight">
                Marrow Registry
              </span>
              <Badge variant="secondary" className="font-mono text-[11px]">
                base-nova
              </Badge>
              <span className="hidden font-mono text-xs text-muted-foreground lg:inline">
                {lastAction}
              </span>
            </div>

            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={() => setCommandOpen(true)}
                className="gap-2 text-muted-foreground"
              >
                <SearchIcon size="sm" />
                <span className="hidden sm:inline">Search...</span>
                <Kbd>⌘K</Kbd>
              </Button>
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  setStylePreset((prev) =>
                    prev === "modern" ? "blueprint" : "modern",
                  )
                }
              >
                {stylePreset === "modern" ? "Modern" : "Blueprint"}
              </Button>
              <Button
                variant="default"
                size="sm"
                onClick={() => setDark((prev) => !prev)}
              >
                {dark ? "Dark" : "Light"}
              </Button>
            </div>
          </div>
        </header>

        <div className="mx-auto flex max-w-7xl">
          <aside className="sticky top-14 hidden h-[calc(100vh-3.5rem)] w-56 shrink-0 border-r border-border px-4 py-8 md:block">
            <nav className="space-y-6" aria-label="Component navigation">
              {NAV_GROUPS.map((group) => (
                <div key={group.title} className="space-y-1.5">
                  <div className="px-2 text-xs font-semibold text-foreground">
                    {group.title}
                  </div>
                  <ul className="space-y-0.5">
                    {group.items.map((item) => (
                      <li key={item.id}>
                        <a
                          href={`#${item.id}`}
                          className="block rounded-md px-2 py-1.5 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                        >
                          {item.label}
                        </a>
                      </li>
                    ))}
                  </ul>
                </div>
              ))}
            </nav>
          </aside>

          <main className="min-w-0 flex-1 space-y-12 px-6 py-10 md:px-10">
            <section id="overview" className="scroll-mt-20 space-y-4">
              <div className="space-y-2">
                <h1 className="text-3xl font-semibold tracking-tight text-foreground">
                  Clean, composable UI for network tooling.
                </h1>
                <p className="max-w-2xl text-base text-muted-foreground">
                  Built on official shadcn{" "}
                  <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
                    base-nova
                  </code>{" "}
                  primitives, Base UI, Tabler 1.5px icons, and Geist typography.
                  Switch between Modern and Blueprint sharp corners with one
                  token.
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <InstallChip cmd="npx shadcn@latest add @marrow/marrow-theme" />
                <InstallChip cmd="npx shadcn@latest add @marrow/drift-banner" />
              </div>
            </section>

            <PreviewSection
              id="buttons"
              title="Buttons & Badges"
              description="Standard official shadcn variants with monochrome zinc hierarchy."
              install="npx shadcn@latest add @marrow/button @marrow/badge"
            >
              <div className="space-y-6">
                <div className="flex flex-wrap items-center gap-2">
                  <Button variant="default">Primary</Button>
                  <Button variant="secondary">Secondary</Button>
                  <Button variant="outline">Outline</Button>
                  <Button variant="ghost">Ghost</Button>
                  <Button variant="destructive">Destructive</Button>
                  <Button variant="link">Link</Button>
                  <Button variant="outline" disabled>
                    Disabled
                  </Button>
                </div>
                <Separator />
                <div className="flex flex-wrap items-center gap-2">
                  <Badge>Default</Badge>
                  <Badge variant="secondary">b/agent-42</Badge>
                  <Badge variant="outline">Read-only</Badge>
                  <Badge variant="destructive" className="font-mono">
                    CONSTRAINT_VIOLATION
                  </Badge>
                  <Badge variant="outline" className="font-mono tabular-nums">
                    42@7
                  </Badge>
                </div>
              </div>
            </PreviewSection>

            <PreviewSection
              id="inputs"
              title="Inputs & Forms"
              description="Text fields, Select, searchable Combobox, Textarea, Checkbox, and Switch."
              install="npx shadcn@latest add @marrow/input @marrow/select @marrow/combobox"
            >
              <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="asn-input">Autonomous System (ASN)</Label>
                  <Input
                    id="asn-input"
                    defaultValue="65001"
                    className="font-mono tabular-nums"
                  />
                  <p className="text-xs text-muted-foreground">
                    Enter an integer from 1 to 4294967294.
                  </p>
                </div>

                <div className="space-y-2">
                  <Label htmlFor="mtu-input">Interface MTU</Label>
                  <Input
                    id="mtu-input"
                    defaultValue="9216"
                    aria-invalid
                    className="font-mono tabular-nums"
                  />
                  <p className="text-xs text-destructive">
                    CONSTRAINT_VIOLATION: Value must sit inside [1500, 9000].
                  </p>
                </div>

                <div className="space-y-2">
                  <Label>Export Format</Label>
                  <Select
                    value={exportFormat}
                    onValueChange={(value) => {
                      if (typeof value === "string") {
                        setExportFormat(value);
                        setLastAction(`Selected format ${value}`);
                      }
                    }}
                  >
                    <SelectTrigger className="w-full font-mono">
                      <SelectValue placeholder="Choose format" />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="yaml">yaml</SelectItem>
                      <SelectItem value="ndjson">ndjson</SelectItem>
                      <SelectItem value="csv">csv</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                <div className="space-y-2">
                  <Label>Parent Device (entity_ref)</Label>
                  <Combobox
                    items={ENTITY_REF_OPTIONS}
                    value={selectedRef}
                    onValueChange={(value) => {
                      setSelectedRef(value);
                      setLastAction(`Selected entity_ref ${value ?? "none"}`);
                    }}
                  >
                    <ComboboxInput
                      placeholder="Filter entity_ref..."
                      className="w-full font-mono"
                    />
                    <ComboboxContent>
                      <ComboboxEmpty>No matching entity_ref.</ComboboxEmpty>
                      <ComboboxList>
                        {(item: string) => (
                          <ComboboxItem key={item} value={item}>
                            {item}
                          </ComboboxItem>
                        )}
                      </ComboboxList>
                    </ComboboxContent>
                  </Combobox>
                </div>

                <div className="space-y-2 md:col-span-2">
                  <Label htmlFor="rationale">Proposal Rationale</Label>
                  <Textarea
                    id="rationale"
                    placeholder="Describe why this Branch modifies tor-leaf-02 MTU..."
                  />
                </div>

                <div className="flex flex-wrap items-center gap-6 md:col-span-2">
                  <label className="flex cursor-pointer items-center gap-2 text-sm">
                    <Checkbox
                      checked={adoptChecked}
                      onCheckedChange={(checked) =>
                        setAdoptChecked(Boolean(checked))
                      }
                    />
                    <span>Select Drift row</span>
                  </label>
                  <label className="flex cursor-pointer items-center gap-2 text-sm">
                    <Switch
                      checked={adminUp}
                      onCheckedChange={(checked) =>
                        setAdminUp(Boolean(checked))
                      }
                    />
                    <span>{adminUp ? "Admin Up" : "Admin Down"}</span>
                  </label>
                </div>
              </div>
            </PreviewSection>

            <PreviewSection
              id="tabs"
              title="Tabs & Collapsible"
              description="Segmented pill tabs, underline tabs, Card layout, and collapsible sections."
              install="npx shadcn@latest add @marrow/tabs @marrow/collapsible @marrow/card"
            >
              <div className="space-y-6">
                <Tabs defaultValue="intended">
                  <TabsList>
                    <TabsTrigger value="intended">Intended</TabsTrigger>
                    <TabsTrigger value="observed">Observed</TabsTrigger>
                    <TabsTrigger value="relations">Relations</TabsTrigger>
                  </TabsList>
                  <TabsContent value="intended" className="pt-3">
                    <Card>
                      <CardHeader>
                        <CardTitle className="flex items-center gap-2 font-mono text-sm">
                          <span>tor-leaf-01</span>
                          <PlaneChip plane="intended" />
                        </CardTitle>
                        <CardDescription>
                          Desired state authored on Branch b/agent-42.
                        </CardDescription>
                      </CardHeader>
                      <CardContent className="flex flex-wrap items-center gap-4 font-mono text-xs tabular-nums text-muted-foreground">
                        <span>role=leaf</span>
                        <span>mtu=9000</span>
                        <span>asn=65001</span>
                      </CardContent>
                    </Card>
                  </TabsContent>
                  <TabsContent value="observed" className="pt-3">
                    <Card>
                      <CardHeader>
                        <CardTitle className="flex items-center gap-2 font-mono text-sm">
                          <span>tor-leaf-02</span>
                          <PlaneChip plane="observed" />
                        </CardTitle>
                        <CardDescription>
                          Reported by rcn_netbox-sync on Snapshot 42@7.
                        </CardDescription>
                      </CardHeader>
                      <CardContent className="flex flex-wrap items-center gap-4 font-mono text-xs tabular-nums text-muted-foreground">
                        <span>mtu=9216</span>
                        <span>admin=up</span>
                      </CardContent>
                    </Card>
                  </TabsContent>
                  <TabsContent value="relations" className="pt-3">
                    <Card>
                      <CardContent className="py-4 font-mono text-xs tabular-nums text-muted-foreground">
                        tor-leaf-01 --[uplink]--&gt; spine-01 (et-0/0/49,
                        100G-LR4)
                      </CardContent>
                    </Card>
                  </TabsContent>
                </Tabs>

                <Collapsible
                  defaultOpen
                  className="rounded-lg border border-border"
                >
                  <CollapsibleTrigger className="flex w-full items-center justify-between px-4 py-2.5 text-sm font-medium hover:bg-muted/50">
                    <span>BGP Peer Section</span>
                    <ChevronDownIcon size="sm" className="text-muted-foreground" />
                  </CollapsibleTrigger>
                  <CollapsibleContent className="border-t border-border px-4 py-3">
                    <div className="flex flex-wrap items-center justify-between gap-2 font-mono text-xs tabular-nums">
                      <span>neighbor 10.40.0.1 remote-as 65100</span>
                      <SecretPill
                        label="md5"
                        value="vault://kv/prod/bgp/peer-65100"
                      />
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              </div>
            </PreviewSection>

            <PreviewSection
              id="overlays"
              title="Overlays & Menus"
              description="Sheet drawers, Dialog modals, Popover, Tooltip, Dropdown Menu, and Scroll Area."
              install="npx shadcn@latest add @marrow/sheet @marrow/dialog @marrow/dropdown-menu"
            >
              <div className="space-y-6">
                <div className="flex flex-wrap items-center gap-2">
                  <Sheet>
                    <SheetTrigger render={<Button variant="outline" />}>
                      Open Sheet
                    </SheetTrigger>
                    <SheetContent>
                      <SheetHeader>
                        <SheetTitle>Entity Detail</SheetTitle>
                        <SheetDescription>
                          Inspect Provenance, Drift, and Field Owners without
                          leaving the list.
                        </SheetDescription>
                      </SheetHeader>
                      <div className="space-y-4 px-4">
                        <div className="flex flex-wrap items-center gap-2">
                          <PlaneChip plane="intended" />
                          <StatusDot status="ok" label="In sync" />
                        </div>
                        <SecretPill
                          label="bgp_md5"
                          value="vault://kv/prod/bgp/md5-key"
                        />
                        <div>
                          <OwnerLock principalId="rcn_netbox-sync" />
                        </div>
                      </div>
                    </SheetContent>
                  </Sheet>

                  <Dialog>
                    <DialogTrigger render={<Button variant="outline" />}>
                      Open Dialog
                    </DialogTrigger>
                    <DialogContent>
                      <DialogHeader>
                        <DialogTitle>Stage Mutation Proposal</DialogTitle>
                        <DialogDescription>
                          Commit 2 Drift adoptions to Branch b/agent-42 at
                          Snapshot 42@7.
                        </DialogDescription>
                      </DialogHeader>
                      <DialogFooter>
                        <Button
                          onClick={() =>
                            setLastAction("Confirmed proposal dialog")
                          }
                        >
                          Submit Proposal
                        </Button>
                      </DialogFooter>
                    </DialogContent>
                  </Dialog>

                  <Popover>
                    <PopoverTrigger render={<Button variant="outline" />}>
                      Port Popover
                    </PopoverTrigger>
                    <PopoverContent>
                      <PopoverTitle className="font-mono">
                        et-0/0/1 · 100G-LR4
                      </PopoverTitle>
                      <PopoverDescription>
                        Peer spine-01 (et-0/0/12). MTU 9000. Optic temp 34 C.
                      </PopoverDescription>
                      <Separator className="my-2" />
                      <StatusDot status="ok" label="Link up" />
                    </PopoverContent>
                  </Popover>

                  <Tooltip>
                    <TooltipTrigger render={<Button variant="outline" />}>
                      Hover Tooltip
                    </TooltipTrigger>
                    <TooltipContent className="font-mono tabular-nums">
                      et-0/0/1 · 100G-LR4 · Up · MTU 9000
                    </TooltipContent>
                  </Tooltip>

                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="outline" />}>
                      Branch Menu
                    </DropdownMenuTrigger>
                    <DropdownMenuContent>
                      <DropdownMenuGroup>
                        <DropdownMenuLabel>b/agent-42</DropdownMenuLabel>
                        <DropdownMenuItem
                          onClick={() => setLastAction("Propose Mutation")}
                        >
                          <span>Propose Mutation</span>
                          <DropdownMenuShortcut>P</DropdownMenuShortcut>
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onClick={() =>
                            setLastAction(`Export ${exportFormat}`)
                          }
                        >
                          <span>Export {exportFormat.toUpperCase()}</span>
                          <DropdownMenuShortcut>E</DropdownMenuShortcut>
                        </DropdownMenuItem>
                      </DropdownMenuGroup>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem
                        variant="destructive"
                        onClick={() => setLastAction("Rebase Branch")}
                      >
                        <span>Rebase Branch</span>
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>

                <ScrollArea className="h-32 rounded-lg border border-border bg-muted/30">
                  <div className="divide-y divide-border p-3 font-mono text-xs tabular-nums text-muted-foreground">
                    {DEMO_LOG_LINES.map((line) => (
                      <div key={line} className="py-1 whitespace-nowrap">
                        {line}
                      </div>
                    ))}
                  </div>
                </ScrollArea>
              </div>
            </PreviewSection>

            <PreviewSection
              id="table"
              title="Data Table"
              description="Clean horizontal-divider table paired with Marrow plane and status chips."
              install="npx shadcn@latest add @marrow/table"
            >
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Entity</TableHead>
                    <TableHead>Schema Kind</TableHead>
                    <TableHead>Plane</TableHead>
                    <TableHead>State</TableHead>
                    <TableHead className="text-right">Snapshot</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {DEMO_ENTITIES.map((row) => (
                    <TableRow key={row.id}>
                      <TableCell className="font-medium">{row.slug}</TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {row.kind}
                      </TableCell>
                      <TableCell>
                        <PlaneChip plane={row.plane} />
                      </TableCell>
                      <TableCell>
                        <StatusDot
                          status={row.status}
                          label={row.statusLabel}
                          mono={row.status === "error"}
                        />
                      </TableCell>
                      <TableCell className="text-right font-mono text-xs tabular-nums text-muted-foreground">
                        {row.snapshot}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </PreviewSection>

            <PreviewSection
              id="blocks"
              title="Marrow Domain Blocks"
              description="Dual-plane chips, status indicators, masked secret refs, owner locks, and Drift banners."
              install="npx shadcn@latest add @marrow/plane-chip @marrow/secret-pill @marrow/drift-banner"
            >
              <div className="space-y-5">
                <DriftBanner
                  branchName="b/agent-42"
                  count={2}
                  onAdopt={() =>
                    setLastAction("Staged Adopt Observed into Branch")
                  }
                />
                <div className="flex flex-wrap items-center gap-3">
                  <PlaneChip plane="intended" />
                  <PlaneChip plane="observed" />
                  <PlaneChip plane="observed" untrustedText={false} />
                  <SecretPill
                    label="bgp_md5"
                    value="vault://kv/prod/bgp/md5-key"
                  />
                  <OwnerLock principalId="rcn_cfg-generator" />
                </div>
                <div className="flex flex-wrap items-center gap-5">
                  <StatusDot status="ok" label="In sync" />
                  <StatusDot status="drift" label="Drift" />
                  <StatusDot status="muted" label="Pending" />
                  <StatusDot status="error" label="CONTEXT_CHANGED" mono />
                </div>
              </div>
            </PreviewSection>

            <PreviewSection
              id="icons"
              title="Icons & Hardware Glyphs"
              description="Centralized Tabler 1.5px stroke icons and matching custom network port SVGs."
              install="npx shadcn@latest add @marrow/icons @marrow/hardware-icons"
            >
              <div className="space-y-6">
                <div className="grid grid-cols-4 gap-2 sm:grid-cols-8">
                  {SEMANTIC_ICONS.map(({ name, Icon }) => (
                    <div
                      key={name}
                      className="flex flex-col items-center gap-1.5 rounded-lg border border-border bg-background p-3 text-foreground"
                    >
                      <Icon size="md" />
                      <span className="font-mono text-[10px] text-muted-foreground">
                        {name}
                      </span>
                    </div>
                  ))}
                </div>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
                  {HARDWARE_ICONS.map(({ name, Icon }) => (
                    <div
                      key={name}
                      className="flex items-center gap-2.5 rounded-lg border border-border bg-background px-3 py-2.5 text-foreground"
                    >
                      <Icon size="md" />
                      <span className="font-mono text-xs">{name}</span>
                    </div>
                  ))}
                </div>
              </div>
            </PreviewSection>
          </main>
        </div>

        <CommandDialog open={commandOpen} onOpenChange={setCommandOpen}>
          <CommandInput placeholder="Search Schema Kinds, Branches, or Drift..." />
          <CommandList>
            <CommandEmpty>No matching commands.</CommandEmpty>
            <CommandGroup heading="Schema Kinds">
              <CommandItem
                onSelect={() => {
                  setLastAction("Selected net.core.Device");
                  setCommandOpen(false);
                }}
              >
                <ServerIcon size="sm" />
                <span>net.core.Device</span>
                <CommandShortcut>148</CommandShortcut>
              </CommandItem>
            </CommandGroup>
            <CommandGroup heading="Branches">
              <CommandItem
                onSelect={() => {
                  setLastAction("Switched context to main");
                  setCommandOpen(false);
                }}
              >
                <BranchIcon size="sm" />
                <span>main</span>
                <CommandShortcut>g b</CommandShortcut>
              </CommandItem>
            </CommandGroup>
            <CommandGroup heading="Drift">
              <CommandItem
                onSelect={() => {
                  setLastAction("Opened Drift Inbox");
                  setCommandOpen(false);
                }}
              >
                <DriftIcon size="sm" />
                <span>Open Drift Inbox</span>
                <CommandShortcut>g d</CommandShortcut>
              </CommandItem>
            </CommandGroup>
          </CommandList>
        </CommandDialog>
      </div>
    </TooltipProvider>
  );
}
