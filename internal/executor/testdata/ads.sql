-- The store's advertising data, in its own schema. Load store.sql first: it
-- creates the orders that conversions reference and the reader role.
begin;

create schema ads;

create table ads.campaigns (
    id bigint primary key,
    name text not null,
    channel text not null
);

create table ads.daily_stats (
    campaign_id bigint not null references ads.campaigns (id),
    day date not null,
    impressions bigint not null,
    clicks bigint not null,
    spend_micros bigint not null,
    primary key (campaign_id, day)
);

create table ads.conversions (
    order_id uuid not null references public.orders (id),
    attribution_model text not null,
    campaign_id bigint not null references ads.campaigns (id),
    primary key (order_id, attribution_model)
);

-- Catalog documentation. Introspection reads these comments live. The unit of
-- spend_micros and the repeated orders in conversions are defined here.
comment on table ads.campaigns is 'One row per advertising campaign, including those not yet shown to anyone.';
comment on column ads.campaigns.id is 'Campaign ID assigned by the ad platform.';
comment on column ads.campaigns.channel is 'Where the ads run: search, video, or display.';
comment on table ads.daily_stats is 'Delivery per campaign and day.';
comment on column ads.daily_stats.impressions is 'Times an ad was shown; can be 0.';
comment on column ads.daily_stats.spend_micros is 'Amount spent, in millionths of a US dollar; divide by 1000000 for dollars.';
comment on table ads.conversions is 'Orders credited to campaigns. Every order appears once per attribution model, so choose one model before counting orders or adding sales.';
comment on column ads.conversions.attribution_model is 'first_click or last_click: which ad click gets the credit.';

-- These IDs exceed 2^53 and differ only in the last digit. A client that reads
-- them as floating-point numbers sees one ID four times.
insert into ads.campaigns (id, name, channel) values
    (120210000000000001, 'Brand search', 'search'),
    (120210000000000002, 'Winter video', 'video'),
    (120210000000000003, 'Retargeting', 'display'),
    (120210000000000004, 'Spring launch', 'display');

-- Brand search has a 5% day and a 1.67% day of different sizes, so averaging the
-- daily rates (3.33%) is not its click-through rate (2.5%).
insert into ads.daily_stats (campaign_id, day, impressions, clicks, spend_micros) values
    (120210000000000001, '2026-01-04', 1000, 50, 25000000),
    (120210000000000001, '2026-01-20', 3000, 50, 35000000),
    (120210000000000002, '2026-01-04', 10000, 20, 40500000),
    (120210000000000003, '2026-02-09', 500, 10, 5250000),
    (120210000000000004, '2026-02-09', 0, 0, 0);

insert into ads.conversions (order_id, attribution_model, campaign_id) values
    ('a0000000-0000-4000-8000-000000000001', 'first_click', 120210000000000002),
    ('a0000000-0000-4000-8000-000000000001', 'last_click', 120210000000000001),
    ('a0000000-0000-4000-8000-000000000002', 'first_click', 120210000000000001),
    ('a0000000-0000-4000-8000-000000000002', 'last_click', 120210000000000001),
    ('a0000000-0000-4000-8000-000000000004', 'first_click', 120210000000000001),
    ('a0000000-0000-4000-8000-000000000004', 'last_click', 120210000000000001),
    ('a0000000-0000-4000-8000-000000000005', 'first_click', 120210000000000002),
    ('a0000000-0000-4000-8000-000000000005', 'last_click', 120210000000000002),
    ('a0000000-0000-4000-8000-000000000007', 'first_click', 120210000000000001),
    ('a0000000-0000-4000-8000-000000000007', 'last_click', 120210000000000003);

grant usage on schema ads to querylynx_store_ro;
grant select on ads.campaigns, ads.daily_stats, ads.conversions to querylynx_store_ro;

commit;
