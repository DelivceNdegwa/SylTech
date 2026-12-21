-- Django is gone: its own tables go with it (nothing of Syltech's points at them), and so do the "_like" copies of
-- indexes it made for LIKE 'abc%' searches, which syld never runs (three of them sat on the payments table, so
-- every payment paid for them).
DROP TABLE IF EXISTS django_admin_log, django_session, accounts_user_groups, accounts_user_user_permissions,
    auth_group_permissions, auth_group, auth_permission, django_content_type, django_migrations;

DROP INDEX IF EXISTS accounts_user_email_b2644a56_like, billing_invoice_number_b2bb8a8d_like,
    content_legalpage_kind_09a4fc40_like, content_post_slug_efa80cd5_like, payments_mpesaconfig_c2b_token_b6c450f2_like,
    payments_mpesatransaction_callback_token_db092a32_like, payments_mpesatransaction_checkout_request_id_07dd7cd4_like,
    payments_mpesatransaction_receipt_740f7577_like, routers_router_county_79b86fb2_like,
    routers_setuptemplate_key_4e442166_like, routers_setuptemplateversion_key_aea8669f_like, sms_provider_name_192647d3_like,
    subscribers_voucherbatch_for_phone_32036af5_like, tenancy_isp_slug_3f83c392_like, tenancy_tier_code_2dcc4419_like;

-- Paybill money nobody could be matched to, waiting for the ISP: only those rows, so the payments page's count
-- stays a few index entries however many payments there are.
CREATE INDEX IF NOT EXISTS mpesatx_needs_customer_idx ON payments_mpesatransaction (isp_id, created_at DESC)
    WHERE status = 'paid' AND purpose = 'c2b' AND meta @> '{"needs_customer": true}';
