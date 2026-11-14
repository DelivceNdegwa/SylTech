"use client";

import { redirect } from "next/navigation";
import { useCallback, useEffect, useState } from "react";
import { Building2, Search } from "lucide-react";

import { Alert, Button, EmptyState, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError, type ISPRow, type Page, type Tier } from "@/lib/api";
import { useSession } from "@/lib/session";

const STATUS_LED = { active: "green", expired: "amber", suspended: "red" } as const;
const STATUS_TEXT = { active: "Active", expired: "Plan expired", suspended: "Suspended" } as const;

export default function PlatformISPsPage() {
  const { user } = useSession();
  if (!user.is_platform_admin) redirect("/overview");
  return <PlatformISPsPageInner />;
}

function PlatformISPsPageInner() {
  const [q, setQ] = useState("");
  const [status, setStatus] = useState("");
  const [page, setPage] = useState(1);
  const [data, setData] = useState<Page<ISPRow> | null>(null);
  const [tiers, setTiers] = useState<Tier[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<string | null>(null);

  const load = useCallback(async () => {
    const params = new URLSearchParams({ page: String(page), page_size: "25" });
    if (q.trim()) params.set("q", q.trim());
    if (status) params.set("status", status);
    try {
      setData(await api<Page<ISPRow>>(`/platform/isps?${params}`));
      setError("");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't load ISPs.");
    }
  }, [q, status, page]);

  useEffect(() => {
    const t = setTimeout(load, 250); // debounce typing
    return () => clearTimeout(t);
  }, [load]);

  useEffect(() => {
    api<Tier[]>("/platform/tiers").then(setTiers).catch(() => {});
  }, []);

  async function update(id: string, body: Record<string, unknown>) {
    setBusy(id);
    try {
      const row = await api<ISPRow>(`/platform/isps/${id}`, { method: "PATCH", body });
      setData((d) => d && { ...d, items: d.items.map((i) => (i.id === id ? row : i)) });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't save the change.");
    } finally {
      setBusy(null);
    }
  }

  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;

  return (
    <>
      <PageHeader title="ISPs" description="Every business using Syltech. Change a plan or suspend access here." />

      <div className="mb-5 flex flex-wrap gap-3">
        <label className="relative min-w-64 flex-1">
          <span className="sr-only">Search ISPs</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
          <input
            value={q}
            onChange={(e) => {
              setQ(e.target.value);
              setPage(1);
            }}
            placeholder="Search by name, email or phone"
            className="h-10 w-full rounded-lg border border-line-strong bg-surface pl-9 pr-3 focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/15"
          />
        </label>
        <label>
          <span className="sr-only">Filter by status</span>
          <select
            value={status}
            onChange={(e) => {
              setStatus(e.target.value);
              setPage(1);
            }}
            className="h-10 rounded-lg border border-line-strong bg-surface px-3 focus:border-teal focus:outline-none"
          >
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="expired">Plan expired</option>
            <option value="suspended">Suspended</option>
          </select>
        </label>
      </div>

      {error && (
        <div className="mb-4">
          <Alert>{error}</Alert>
        </div>
      )}

      {!data ? (
        <Spinner label="Loading ISPs" />
      ) : data.items.length === 0 ? (
        <EmptyState
          icon={<Building2 size={22} />}
          title={q || status ? "No ISPs match" : "No ISPs yet"}
          body={q || status ? "Try a different search or status." : "When an ISP signs up, it appears here."}
        />
      ) : (
        <div className="overflow-x-auto rounded-xl border border-line bg-surface">
          <table className="w-full min-w-[760px] text-left text-sm">
            <thead className="border-b border-line bg-surface-2 text-muted">
              <tr>
                <th scope="col" className="px-5 py-3 font-medium">ISP</th>
                <th scope="col" className="px-5 py-3 font-medium">Plan</th>
                <th scope="col" className="px-5 py-3 font-medium">Status</th>
                <th scope="col" className="px-5 py-3 font-medium">Joined</th>
                <th scope="col" className="px-5 py-3 font-medium"><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {data.items.map((isp) => (
                <tr key={isp.id} className="align-middle">
                  <td className="px-5 py-3.5">
                    <div className="font-medium text-ink">{isp.name}</div>
                    <div className="text-muted">{isp.owner_email} &nbsp;{isp.phone}</div>
                  </td>
                  <td className="px-5 py-3.5">
                    <label className="sr-only" htmlFor={`tier-${isp.id}`}>Plan for {isp.name}</label>
                    <select
                      id={`tier-${isp.id}`}
                      value={tiers.find((t) => t.code === isp.tier_code)?.id ?? ""}
                      disabled={busy === isp.id || !tiers.length}
                      onChange={(e) => update(isp.id, { tier_id: Number(e.target.value) })}
                      className="h-9 rounded-md border border-line-strong bg-surface px-2"
                    >
                      {tiers.map((t) => (
                        <option key={t.id} value={t.id}>{t.name}</option>
                      ))}
                    </select>
                  </td>
                  <td className="px-5 py-3.5">
                    <Led color={STATUS_LED[isp.status]}>{STATUS_TEXT[isp.status]}</Led>
                  </td>
                  <td className="px-5 py-3.5 text-ink-2">
                    {new Date(isp.created_at).toLocaleDateString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", year: "numeric" })}
                  </td>
                  <td className="px-5 py-3.5 text-right">
                    {isp.status === "suspended" ? (
                      <Button variant="secondary" className="h-8 px-3 text-sm" loading={busy === isp.id}
                        onClick={() => update(isp.id, { status: "active" })}>
                        Reactivate
                      </Button>
                    ) : (
                      <Button variant="danger" className="h-8 px-3 text-sm" loading={busy === isp.id}
                        onClick={() => update(isp.id, { status: "suspended" })}>
                        Suspend
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="flex items-center justify-between border-t border-line px-5 py-3 text-sm text-muted">
            <span>{data.total} ISP{data.total === 1 ? "" : "s"}</span>
            <div className="flex items-center gap-2">
              <Button variant="ghost" className="h-8 px-3" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>Previous</Button>
              <span>Page {page} of {pages}</span>
              <Button variant="ghost" className="h-8 px-3" disabled={page >= pages} onClick={() => setPage((p) => p + 1)}>Next</Button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
