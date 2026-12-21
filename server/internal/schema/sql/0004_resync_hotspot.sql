-- Hotspot packages now carry a 30-day MAC cookie (phones get back in without signing in again) and may have no
-- device limit; hotspots get the mac-cookie sign-in method. Mark every router so the next package sync puts it there.
UPDATE routers_router SET packages_changed_at = now();
