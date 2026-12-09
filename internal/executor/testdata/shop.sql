-- Fixed data for an empty, disposable database, separate from the fleet fixture.
-- Set the reader password separately.
begin;

-- Tickets name a vehicle by VIN, not by a key: the fleet lives in another
-- database, so nothing here can reference it.
create table public.repair_tickets (
    id bigint primary key,
    vin text not null,
    opened_at timestamptz not null,
    closed_at timestamptz,
    category text not null,
    estimate_cents integer not null
);

-- Catalog documentation. Introspection reads these comments live. An open ticket
-- and the unit of estimate_cents cannot be read from the names; the comments
-- define them.
comment on table public.repair_tickets is 'Repair tickets from the service shop, one per repair, for fleet vehicles and walk-in customers.';
comment on column public.repair_tickets.vin is 'Vehicle identification number; for fleet vehicles it matches vin in the fleet vehicles table.';
comment on column public.repair_tickets.opened_at is 'When the vehicle was checked in for the repair.';
comment on column public.repair_tickets.closed_at is 'When the repair was finished; NULL while the ticket is open.';
comment on column public.repair_tickets.category is 'Repair area: battery, brakes, software, or tires.';
comment on column public.repair_tickets.estimate_cents is 'Estimated repair cost, in US cents; divide by 100 for dollars.';

-- FLEET-03, the vehicle in maintenance, has two open tickets and one closed one.
-- FLEET-01 is in service but has an open ticket, and WALKIN-17 is not a fleet
-- vehicle, so "open tickets" alone is not "open tickets for the vehicle in
-- maintenance".
insert into public.repair_tickets (id, vin, opened_at, closed_at, category, estimate_cents) values
    (1, 'FLEET-04', '2025-06-10 15:00:00+00', '2025-06-20 17:00:00+00', 'battery', 320000),
    (2, 'FLEET-03', '2025-11-02 14:00:00+00', '2025-11-03 10:00:00+00', 'tires', 64000),
    (3, 'FLEET-02', '2026-01-05 09:00:00+00', '2026-01-05 16:00:00+00', 'software', 9900),
    (4, 'FLEET-03', '2026-01-18 09:00:00+00', null, 'battery', 185000),
    (5, 'FLEET-03', '2026-01-18 09:30:00+00', null, 'software', 12500),
    (6, 'WALKIN-17', '2026-01-20 11:00:00+00', null, 'brakes', 38000),
    (7, 'FLEET-01', '2026-02-03 08:00:00+00', null, 'brakes', 42000);

-- Create the reader only once: a reload keeps the existing role and its password,
-- so the reader's connection string stays valid. It is not the fleet reader, so
-- each connection reads only its own database.
do $$
begin
    if not exists (select from pg_roles where rolname = 'querylynx_shop_ro') then
        create role querylynx_shop_ro login;
    end if;
end
$$;
grant usage on schema public to querylynx_shop_ro;
grant select on public.repair_tickets to querylynx_shop_ro;

commit;
