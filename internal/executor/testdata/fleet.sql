-- Fixed data for an empty, disposable database. Set the reader password separately.
begin;

create table public.vehicles (
    id bigint primary key,
    vin text not null unique,
    model text not null,
    status smallint not null
);

create table public.charging_sessions (
    id bigint primary key,
    vehicle_id bigint not null references public.vehicles(id),
    location_type text not null,
    kwh_added numeric(6, 2) not null,
    cost_usd numeric(7, 2) not null
);

create table public.trips (
    id bigint primary key,
    vehicle_id bigint not null references public.vehicles(id),
    started_at timestamptz not null,
    distance_km numeric(7, 1) not null,
    energy_used integer not null
);

-- Catalog documentation. Introspection reads these comments live. status and
-- energy_used cannot be interpreted from their names; their comments define them.
comment on table public.vehicles is 'Vehicles registered to the fleet, including retired ones.';
comment on column public.vehicles.vin is 'Vehicle identification number; unique per vehicle.';
comment on column public.vehicles.model is 'Vehicle model code, e.g. model_3.';
comment on column public.vehicles.status is 'Operational status code: 1 = in service, 2 = in maintenance, 3 = retired.';
comment on table public.charging_sessions is 'One row per completed charging session.';
comment on column public.charging_sessions.location_type is 'Where the vehicle charged: home, supercharger, or public.';
comment on column public.charging_sessions.kwh_added is 'Energy added to the battery, in kilowatt-hours (kWh).';
comment on column public.charging_sessions.cost_usd is 'Amount billed for the session, in US dollars.';
comment on table public.trips is 'One row per trip.';
comment on column public.trips.started_at is 'Trip start time.';
comment on column public.trips.distance_km is 'Distance driven, in kilometers.';
comment on column public.trips.energy_used is 'Battery energy consumed during the trip, in watt-hours (Wh); divide by 1000 for kWh.';

insert into public.vehicles (id, vin, model, status) values
    (1, 'FLEET-01', 'model_3', 1),
    (2, 'FLEET-02', 'model_3', 1),
    (3, 'FLEET-03', 'model_y', 2),
    (4, 'FLEET-04', 'model_s', 3);

insert into public.charging_sessions (id, vehicle_id, location_type, kwh_added, cost_usd) values
    (1, 1, 'home', 20, 4.25),
    (2, 1, 'supercharger', 45, 13.75),
    (3, 2, 'home', 15, 3.50),
    (4, 3, 'supercharger', 35, 10.25),
    (5, 3, 'public', 10, 5.10);

insert into public.trips (id, vehicle_id, started_at, distance_km, energy_used) values
    (1, 1, '2026-01-01 00:00:00+00', 10, 1500),
    (2, 1, '2026-01-15 12:00:00+00', 30, 4500),
    (3, 1, '2026-02-01 00:00:00+00', 50, 7500),
    (4, 2, '2026-01-15 12:00:00+00', 90, 14400),
    (5, 3, '2026-01-16 12:00:00+00', 25, 3750),
    (6, 3, '2026-01-17 12:00:00+00', 35, 5250);

-- Create the reader only once: a reload keeps the existing role and its password,
-- so the reader's connection string stays valid.
do $$
begin
    if not exists (select from pg_roles where rolname = 'querylynx_test_ro') then
        create role querylynx_test_ro login;
    end if;
end
$$;
grant usage on schema public to querylynx_test_ro;
grant select on public.vehicles, public.charging_sessions, public.trips to querylynx_test_ro;

commit;
