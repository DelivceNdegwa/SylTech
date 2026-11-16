export type InvoiceStatus = "accruing" | "due" | "partially_paid" | "paid" | "failed" | "reversed";
export type Invoice = {
  id: string; number: string; isp: { id: string; name: string }; period_start: string; period_end: string; due_date: string;
  status: InvoiceStatus; status_reason: string; overdue: boolean;
  pppoe_count: number; pppoe_fee: string; pppoe_band: string; hotspot_count: number; hotspot_fee: string; hotspot_band: string;
  sms_units?: number; sms_rate?: string; sms_fee?: string; staff_count?: number; staff_rate?: string; staff_fee?: string;
  amount: string; amount_paid: string; balance: string; currency: string; paid_at: string | null;
};
export type Entry = {
  id: number; kind: "payment" | "payment_failed" | "reversal" | "status" | "note"; amount: string; method: string; reference: string;
  from_status: string; to_status: string; reason: string; actor: string; at: string; reversible: boolean;
};
export type InvoiceDetail = Invoice & { entries: Entry[] };

export const INVOICE_STATUS: Record<InvoiceStatus, { label: string; led: "green" | "amber" | "red" | "off" }> = {
  accruing: { label: "This month (running)", led: "off" },
  due: { label: "Due", led: "amber" },
  partially_paid: { label: "Partly paid", led: "amber" },
  paid: { label: "Paid", led: "green" },
  failed: { label: "Payment failed", led: "red" },
  reversed: { label: "Reversed", led: "off" },
};
export const METHOD_LABEL: Record<string, string> = { mpesa: "M-Pesa", kopokopo: "Kopo Kopo", cash: "Cash", bank: "Bank transfer", other: "Other" };
export const ENTRY_LABEL: Record<Entry["kind"], string> = {
  payment: "Payment received", payment_failed: "Payment failed", reversal: "Payment reversed", status: "Status changed", note: "Note",
};

export const monthName = (iso: string) => new Date(iso + "T00:00:00+03:00").toLocaleDateString("en-KE", { month: "long", year: "numeric" });
export const day = (iso: string) => new Date(iso.length === 10 ? iso + "T00:00:00+03:00" : iso).toLocaleDateString("en-KE", { day: "numeric", month: "short", year: "numeric" });
