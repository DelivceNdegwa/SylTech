// Code generated from backend/apps/routers/setup_templates.py; the defaults must match it byte for byte.

package routers

// Templates: the router setup templates platform staff can change (Platform → Settings → Router setup), in
// the order the console lists them.
var Templates = []TemplateSpec{
	{
		Key: "routeros7", Title: "Setup script: RouterOS 7 (WireGuard)",
		Help: "What a RouterOS 7 router runs: the secure tunnel to Syltech, the restricted API user, then a self-check.",
		Default: `# Syltech Telecom setup for {{router_name}}. Paste everything into New Terminal.
/interface ovpn-client remove [find name=syltech-ovpn]
:if ([:len [/interface wireguard find name=syltech-wg]] = 0) do={ /interface wireguard add name=syltech-wg listen-port=13231 private-key="{{wg_private_key}}" comment="Syltech Telecom" } else={ /interface wireguard set [find name=syltech-wg] private-key="{{wg_private_key}}" }
/interface wireguard peers remove [find interface=syltech-wg]
/interface wireguard peers add interface=syltech-wg public-key="{{hub_public_key}}" endpoint-address={{endpoint_host}} endpoint-port={{endpoint_port}} allowed-address={{tunnel_network}} persistent-keepalive=25s comment="Syltech Telecom"
/ip address remove [find interface=syltech-wg]
/ip address add address={{tunnel_address}} interface=syltech-wg comment="Syltech Telecom"
/ip firewall filter remove [find comment~"Syltech Telecom"]
:if ([:len [/ip firewall filter find]] > 0) do={ /ip firewall filter add chain=input in-interface=syltech-wg src-address={{hub_ip}} protocol=tcp dst-port={{api_port}} action=accept comment="Syltech Telecom API" place-before=0 } else={ /ip firewall filter add chain=input in-interface=syltech-wg src-address={{hub_ip}} protocol=tcp dst-port={{api_port}} action=accept comment="Syltech Telecom API" }
:if ([:len [/user group find name=syltech]] = 0) do={ /user group add name=syltech policy=read,write,api,test,policy,sensitive comment="Syltech Telecom" }
:if ([:len [/user find name={{api_user}}]] = 0) do={ /user add name={{api_user}} group=syltech password="{{api_password}}" address={{hub_ip}}/32 comment="Syltech Telecom" } else={ /user set [find name={{api_user}}] group=syltech password="{{api_password}}" address={{hub_ip}}/32 }
/ip service set api disabled=no
:if ([/ping {{ping_target}} count=3] = 0) do={ :put "Syltech: setup saved, but this router has NO INTERNET yet. Connect your internet cable to ether1 and run: /ip dhcp-client add interface=ether1 disabled=no  -- it connects to Syltech by itself once online." } else={ :put "Syltech: setup finished. Return to the Syltech dashboard; it connects within a minute." }
`,
		Placeholders: [][2]string{
			{"router_name", "The router's name (cleaned; for the comment line only)"},
			{"wg_private_key", "This router's WireGuard private key (secret)"},
			{"hub_public_key", "Syltech's WireGuard public key"},
			{"endpoint_host", "Address routers dial (the server's IP)"},
			{"endpoint_port", "WireGuard port (51820)"},
			{"tunnel_network", "The tunnel network, e.g. 10.66.0.0/16"},
			{"tunnel_address", "This router's tunnel address/prefix"},
			{"hub_ip", "Syltech's address inside the tunnel (the only place the API user may log in from)"},
			{"api_port", "RouterOS API port"},
			{"api_user", "Syltech's API username on the router"},
			{"api_password", "That user's password (secret)"},
			{"ping_target", "What the self-check pings"},
		},
		Required: []string{"wg_private_key", "hub_public_key", "endpoint_host", "endpoint_port", "tunnel_address", "hub_ip", "api_user", "api_password"},
	},
	{
		Key: "routeros6", Title: "Setup script: RouterOS 6 (OpenVPN)",
		Help: "What a RouterOS 6 router runs: the OpenVPN tunnel to Syltech (TCP), the restricted API user, a self-check.",
		Default: `# Syltech Telecom setup for {{router_name}} (RouterOS 6). Paste everything into New Terminal.
/interface ovpn-client remove [find name=syltech-ovpn]
/interface ovpn-client add name=syltech-ovpn connect-to={{ovpn_host}} port={{ovpn_port}} mode=ip user={{ovpn_user}} password="{{ovpn_password}}" cipher=aes256 auth=sha1 add-default-route=no comment="Syltech Telecom"
/ip firewall filter remove [find comment~"Syltech Telecom"]
:if ([:len [/ip firewall filter find]] > 0) do={ /ip firewall filter add chain=input in-interface=syltech-ovpn src-address={{hub_ip}} protocol=tcp dst-port={{api_port}} action=accept comment="Syltech Telecom API" place-before=0 } else={ /ip firewall filter add chain=input in-interface=syltech-ovpn src-address={{hub_ip}} protocol=tcp dst-port={{api_port}} action=accept comment="Syltech Telecom API" }
:if ([:len [/user group find name=syltech]] = 0) do={ /user group add name=syltech policy=read,write,api,test,policy,sensitive comment="Syltech Telecom" }
:if ([:len [/user find name={{api_user}}]] = 0) do={ /user add name={{api_user}} group=syltech password="{{api_password}}" address={{hub_ip}}/32 comment="Syltech Telecom" } else={ /user set [find name={{api_user}}] group=syltech password="{{api_password}}" address={{hub_ip}}/32 }
/ip service set api disabled=no
:if ([/ping {{ping_target}} count=3] = 0) do={ :put "Syltech: setup saved, but this router has NO INTERNET yet. Connect your internet cable to ether1 and run: /ip dhcp-client add interface=ether1 disabled=no  -- it connects to Syltech by itself once online." } else={ :put "Syltech: setup finished. Return to the Syltech dashboard; it connects within a minute." }
`,
		Placeholders: [][2]string{
			{"router_name", "The router's name (cleaned; for the comment line only)"},
			{"ovpn_host", "Address routers dial (the server's IP)"},
			{"ovpn_port", "OpenVPN port (1194)"},
			{"ovpn_user", "This router's OpenVPN username"},
			{"ovpn_password", "Its OpenVPN password (secret)"},
			{"hub_ip", "Syltech's address inside the tunnel"},
			{"api_port", "RouterOS API port"},
			{"api_user", "Syltech's API username on the router"},
			{"api_password", "That user's password (secret)"},
			{"ping_target", "What the self-check pings"},
		},
		Required: []string{"ovpn_host", "ovpn_port", "ovpn_user", "ovpn_password", "hub_ip", "api_user", "api_password"},
	},
	{
		Key: "starter", Title: "One-paste starter (RouterOS 6 and 7)",
		Help: "What ISPs copy from the router page. It checks the RouterOS version and downloads the matching setup.",
		Default: `# Syltech Telecom setup for {{router_name}}. Works on RouterOS 6 and 7: paste into New Terminal.
{ :local v [/system resource get version]; :local m [:pick $v 0 1]; :put ("Syltech: RouterOS " . $v . " found. Downloading its setup..."); :do { /tool fetch url=("{{download_url}}" . $m . ".rsc") dst-path="syltech-setup.rsc" check-certificate=no } on-error={ :put "Syltech: could not download the setup. This router has no internet (or no DNS) yet. Connect ether1 to your internet and run /ip dhcp-client add interface=ether1 disabled=no , then paste this again." }; :delay 2s; :if ([:len [/file find name="syltech-setup.rsc"]] > 0) do={ /import file-name="syltech-setup.rsc"; /file remove [find name="syltech-setup.rsc"] } }
`,
		Placeholders: [][2]string{
			{"router_name", "The router's name (cleaned)"},
			{"download_url", "The private, expiring download link (ends with /; the version and .rsc follow)"},
		},
		Required: []string{"download_url"},
	},
	{
		Key: "hotspot_login", Title: "Hotspot sign-in page (login.html)",
		Help:    "The page Syltech puts on a router's hotspot: it sends the customer to the ISP's Syltech page. $(mac), $(ip), $(link-login-only) and $(link-orig-esc) are filled in by the router itself.",
		Default: `<html><head><meta http-equiv="refresh" content="0; url={{portal_url}}?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)"></head><body><a href="{{portal_url}}?mac=$(mac)&ip=$(ip)&login=$(link-login-only)&dst=$(link-orig-esc)">Continue</a></body></html>`,
		Placeholders: [][2]string{
			{"portal_url", "The ISP's Syltech sign-in page, e.g. https://…/portal/neraband-internet"},
		},
		Required: []string{"portal_url"},
	},
}

// previewValues: preview values, never real keys or passwords.
var previewValues = map[string]string{
	"router_name":    "Kawangware tower",
	"wg_private_key": "SAMPLE-PRIVATE-KEY=",
	"hub_public_key": "SAMPLE-HUB-KEY=",
	"endpoint_host":  "203.0.113.10",
	"endpoint_port":  "51820",
	"tunnel_network": "10.66.0.0/16",
	"tunnel_address": "10.66.0.7/16",
	"hub_ip":         "10.66.0.1",
	"api_port":       "8728",
	"api_user":       "syltech-api",
	"api_password":   "SAMPLE-PASSWORD",
	"ping_target":    "203.0.113.10",
	"ovpn_host":      "203.0.113.10",
	"ovpn_port":      "1194",
	"ovpn_user":      "syltech-0123456789abcdef",
	"ovpn_password":  "SAMPLE-PASSWORD",
	"download_url":   "https://syltech.example/api/v1/routers/setup/SAMPLE-TOKEN/",
	"portal_url":     "https://syltech.example/portal/kawangware-net",
}
