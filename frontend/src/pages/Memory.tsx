import { useEffect, useState } from "react";
import { useBlocker, useParams } from "react-router-dom";
import { Plus, RefreshCw } from "lucide-react";
import { changeMemory, listMemory, type MemoryDocument } from "@/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

const blank: MemoryDocument = {
  name: "", type: "project", description: "", body: "", revision: "",
};

export default function Memory() {
  const { agentId = "" } = useParams();
  const [items, setItems] = useState<MemoryDocument[]>([]);
  const [draft, setDraft] = useState(blank);
  const [query, setQuery] = useState("");
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  const [refresh, setRefresh] = useState(0);
  const selected = items.find((item) => item.revision === draft.revision);
  const original = selected ?? blank;
  const dirty = (Object.keys(blank) as (keyof MemoryDocument)[]).some(
    (key) => draft[key] !== original[key],
  );
  const blocker = useBlocker(dirty);
  const bytes = new TextEncoder().encode(draft.body).length;
  const tooLarge = bytes > 32 * 1024;
  const filtered = items.filter((item) =>
    [item.name, item.description, item.body, item.type].some((text) =>
      text.toLowerCase().includes(query.toLowerCase()),
    ),
  );

  useEffect(() => {
    let live = true;
    void listMemory(agentId).then((values) => {
      if (!live) return;
      setItems(values);
      setDraft(values[0] ?? blank);
    }).catch((cause) => {
      if (live) setError(String(cause));
    }).finally(() => {
      if (live) setBusy(false);
    });
    return () => { live = false; };
  }, [agentId, refresh]);

  useEffect(() => {
    if (blocker.state !== "blocked") return;
    if (window.confirm("Discard unsaved memory changes?")) blocker.proceed();
    else blocker.reset();
  }, [blocker]);

  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  function choose(item: MemoryDocument) {
    if (dirty && !window.confirm("Discard unsaved memory changes?")) return false;
    setDraft(item);
    setError("");
    return true;
  }

  async function save(remove: boolean) {
    if (remove && !window.confirm(`Delete memory “${draft.name}” from this agent?`)) return;
    setBusy(true);
    setError("");
    try {
      const saved = await changeMemory(agentId, remove ? "DELETE" : "PUT", draft);
      const next = items.filter((item) => item.name !== draft.name);
      if (saved) next.push(saved);
      setItems(next.sort((a, b) => a.name.localeCompare(b.name)));
      setDraft(saved ?? next[0] ?? blank);
      setQuery("");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="min-h-0 flex-1 overflow-auto">
      <div className="mx-auto max-w-5xl space-y-5 px-4 py-6 md:px-6">
        <header className="flex flex-wrap items-center gap-2">
          <div className="mr-auto">
            <h2 className="text-xl font-semibold">Memory</h2>
            <p className="text-sm text-muted-foreground">Private to this agent and its workers.</p>
          </div>
          <Button variant="outline" size="sm" disabled={busy} onClick={() => {
            if (!choose(original)) return;
            setBusy(true);
            setQuery("");
            setRefresh(refresh + 1);
          }}><RefreshCw />Reload</Button>
          <Button size="sm" disabled={busy} onClick={() => choose(blank)}><Plus />New memory</Button>
        </header>
        <div className="grid gap-5 md:grid-cols-[16rem_minmax(0,1fr)]">
          <aside className="space-y-2">
            <Input type="search" aria-label="Search memory" placeholder="Search memory" value={query}
              onChange={(event) => setQuery(event.target.value)} />
            <div className="max-h-44 overflow-auto md:max-h-[55vh]">
              {filtered.map((item) => (
                <button key={item.name} disabled={busy} aria-pressed={item === selected}
                  className={cn("block w-full rounded-md px-3 py-2 text-left hover:bg-muted", item === selected && "bg-muted")}
                  onClick={() => choose(item)}>
                  <span className="block truncate text-sm font-medium">{item.name}</span>
                  <span className="block truncate text-xs text-muted-foreground">{item.description}</span>
                </button>
              ))}
              {!filtered.length && !busy && <p className="p-2 text-sm text-muted-foreground">
                {query ? "No matches" : "No saved memories"}
              </p>}
            </div>
          </aside>
          <fieldset disabled={busy} className="min-w-0 space-y-4 text-sm">
            <div className="flex gap-3">
              <label className="min-w-0 flex-1 space-y-1">Name
                <Input value={draft.name} disabled={!!selected} placeholder="project-notes"
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
              </label>
              <label className="space-y-1">Type
                <select className="block h-9 rounded-md border bg-background px-2" value={draft.type}
                  onChange={(e) => setDraft({ ...draft, type: e.target.value })}>
                  {["user", "feedback", "project", "reference"].map((type) =>
                    <option key={type}>{type}</option>)}
                </select>
              </label>
            </div>
            <label className="block space-y-1">Description
              <Input value={draft.description} onChange={(e) => setDraft({ ...draft, description: e.target.value })} />
            </label>
            <label className="block space-y-1">Markdown
              <Textarea className="min-h-56 font-mono" value={draft.body}
                onChange={(e) => setDraft({ ...draft, body: e.target.value })} />
            </label>
            {error && <p role="alert" className="break-words text-destructive">{error}</p>}
            <div className="flex flex-wrap items-center gap-3">
              {selected && <Button variant="outline" className="text-destructive" onClick={() => void save(true)}>Delete</Button>}
              <span className={cn("ml-auto text-xs text-muted-foreground", tooLarge && "text-destructive")}>
                {bytes} / 32768 bytes
              </span>
              <Button disabled={!dirty || tooLarge || !draft.name || !draft.description.trim()}
                onClick={() => void save(false)}>Save memory</Button>
            </div>
          </fieldset>
        </div>
      </div>
    </div>
  );
}
