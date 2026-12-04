-- Fixed data for an empty, disposable database. Set the reader password separately.
begin;

create table public.vehicles (
    id bigint primary key,
    vin text not null unique,
    model text not null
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
    distance_km numeric(7, 1) not null
);

insert into public.vehicles (id, vin, model) values
    (1, 'FLEET-01', 'model_3'),
    (2, 'FLEET-02', 'model_3'),
    (3, 'FLEET-03', 'model_y'),
    (4, 'FLEET-04', 'model_s');

insert into public.charging_sessions (id, vehicle_id, location_type, kwh_added, cost_usd) values
    (1, 1, 'home', 20, 4.25),
    (2, 1, 'supercharger', 45, 13.75),
    (3, 2, 'home', 15, 3.50),
    (4, 3, 'supercharger', 35, 10.25),
    (5, 3, 'public', 10, 5.10);

insert into public.trips (id, vehicle_id, started_at, distance_km) values
    (1, 1, '2026-01-01 00:00:00+00', 10),
    (2, 1, '2026-01-15 12:00:00+00', 30),
    (3, 1, '2026-02-01 00:00:00+00', 50),
    (4, 2, '2026-01-15 12:00:00+00', 90),
    (5, 3, '2026-01-16 12:00:00+00', 25),
    (6, 3, '2026-01-17 12:00:00+00', 35);

create role querylynx_test_ro login;
grant usage on schema public to querylynx_test_ro;
grant select on public.vehicles, public.charging_sessions, public.trips to querylynx_test_ro;

commit;
