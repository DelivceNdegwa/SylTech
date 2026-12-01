import { redirect } from "next/navigation";

/** Old per-provider address (and the "My account" links on a provider's Wi-Fi page): the customer has one
 * dashboard for every provider, so this opens it, with that provider's Wi-Fi code ready to sign in. */
export default async function ProviderAccount({ params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  redirect(`/account?from=${encodeURIComponent(slug)}`);
}
