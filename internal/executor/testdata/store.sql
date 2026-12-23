-- An online store, for an empty, disposable database of its own. ads.sql adds
-- the store's advertising data to the same database. Set the reader password
-- separately.
begin;

create type public.order_status as enum ('pending', 'paid', 'shipped', 'cancelled');

create table public.customers (
    id uuid primary key,
    country text not null
);

create table public.orders (
    id uuid primary key,
    customer_id uuid not null references public.customers (id),
    status public.order_status not null,
    placed_at timestamptz not null,
    currency text not null,
    total numeric(12, 2) not null
);

create table public.order_items (
    order_id uuid not null references public.orders (id),
    line_no integer not null,
    sku text not null,
    quantity integer not null,
    unit_price numeric(12, 2) not null,
    primary key (order_id, line_no)
);

create table public.refunds (
    id uuid primary key,
    order_id uuid not null,
    line_no integer not null,
    amount numeric(12, 2) not null,
    foreign key (order_id, line_no) references public.order_items (order_id, line_no)
);

-- Refunds are added up per order before the join. Joining them directly would
-- repeat an order's total once per refund.
create view public.order_net as
select o.id as order_id,
       o.currency,
       o.total as gross,
       coalesce(r.refunded, 0) as refunded,
       o.total - coalesce(r.refunded, 0) as net
from public.orders o
left join (
    select order_id, sum(amount) as refunded
    from public.refunds
    group by order_id
) r on r.order_id = o.id
where o.status in ('paid', 'shipped');

-- Catalog documentation. Introspection reads these comments live. Which orders
-- count as sales, and that amounts are in several currencies, is defined here.
comment on table public.customers is 'Registered customers, including those who never ordered.';
comment on column public.customers.country is 'ISO 3166 country code.';
comment on table public.orders is 'One row per checkout. Only paid and shipped orders are sales; pending and cancelled ones are not.';
comment on column public.orders.currency is 'ISO 4217 code of every amount on this order. Never add amounts in different currencies.';
comment on column public.orders.total is 'Amount of all lines at checkout, before refunds, in the order currency.';
comment on table public.order_items is 'One row per product line of an order.';
comment on column public.order_items.unit_price is 'Price of one unit, in the order currency.';
comment on table public.refunds is 'Refunds against one order line; a line or an order can have several.';
comment on column public.refunds.amount is 'Amount returned to the customer, in the order currency.';
comment on view public.order_net is 'One row per sale (paid or shipped order), with its refunds subtracted.';
comment on column public.order_net.net is 'gross minus refunded, in the order currency.';

insert into public.customers (id, country) values
    ('c0000000-0000-4000-8000-000000000001', 'US'),
    ('c0000000-0000-4000-8000-000000000002', 'DE'),
    ('c0000000-0000-4000-8000-000000000003', 'JP'),
    ('c0000000-0000-4000-8000-000000000004', 'US');

insert into public.orders (id, customer_id, status, placed_at, currency, total) values
    ('a0000000-0000-4000-8000-000000000001', 'c0000000-0000-4000-8000-000000000001', 'shipped', '2026-01-05 10:00:00+00', 'USD', 120.00),
    ('a0000000-0000-4000-8000-000000000002', 'c0000000-0000-4000-8000-000000000002', 'paid', '2026-01-12 09:30:00+00', 'EUR', 45.00),
    ('a0000000-0000-4000-8000-000000000003', 'c0000000-0000-4000-8000-000000000003', 'shipped', '2026-01-20 02:15:00+00', 'JPY', 13500),
    ('a0000000-0000-4000-8000-000000000004', 'c0000000-0000-4000-8000-000000000001', 'cancelled', '2026-01-21 18:00:00+00', 'USD', 90.00),
    ('a0000000-0000-4000-8000-000000000005', 'c0000000-0000-4000-8000-000000000002', 'shipped', '2026-02-02 12:00:00+00', 'EUR', 85.50),
    ('a0000000-0000-4000-8000-000000000006', 'c0000000-0000-4000-8000-000000000001', 'pending', '2026-02-03 08:45:00+00', 'USD', 15.00),
    ('a0000000-0000-4000-8000-000000000007', 'c0000000-0000-4000-8000-000000000001', 'shipped', '2026-02-10 20:00:00+00', 'USD', 45.00);

insert into public.order_items (order_id, line_no, sku, quantity, unit_price) values
    ('a0000000-0000-4000-8000-000000000001', 1, 'MUG', 2, 15.00),
    ('a0000000-0000-4000-8000-000000000001', 2, 'KETTLE', 1, 90.00),
    ('a0000000-0000-4000-8000-000000000002', 1, 'MUG', 3, 15.00),
    ('a0000000-0000-4000-8000-000000000003', 1, 'KETTLE', 1, 13500),
    ('a0000000-0000-4000-8000-000000000004', 1, 'KETTLE', 1, 90.00),
    ('a0000000-0000-4000-8000-000000000005', 1, 'KETTLE', 1, 85.50),
    ('a0000000-0000-4000-8000-000000000006', 1, 'MUG', 1, 15.00),
    ('a0000000-0000-4000-8000-000000000007', 1, 'MUG', 3, 15.00);

-- The first order has two refunds on different lines; the fifth is fully refunded.
insert into public.refunds (id, order_id, line_no, amount) values
    ('f0000000-0000-4000-8000-000000000001', 'a0000000-0000-4000-8000-000000000001', 1, 15.00),
    ('f0000000-0000-4000-8000-000000000002', 'a0000000-0000-4000-8000-000000000001', 2, 20.00),
    ('f0000000-0000-4000-8000-000000000003', 'a0000000-0000-4000-8000-000000000005', 1, 85.50);

-- Create the reader only once: a reload keeps the existing role and its password,
-- so the reader's connection string stays valid.
do $$
begin
    if not exists (select from pg_roles where rolname = 'querylynx_store_ro') then
        create role querylynx_store_ro login;
    end if;
end
$$;
grant usage on schema public to querylynx_store_ro;
grant select on public.customers, public.orders, public.order_items, public.refunds, public.order_net
    to querylynx_store_ro;

commit;
