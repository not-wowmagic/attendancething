"""Regression (sol-loop S1): two live clients must stay bound to their
own DBs when requests interleave. `app.dependency_overrides` is global,
so without per-request rebinding the second client hijacks the first.
"""


def test_interleaved_clients_keep_their_own_databases(client_factory):
    client_a, _ = client_factory(event_window="open")
    client_b, _ = client_factory(event_window=None)

    assert "Seed Event" in client_a.get("/").text
    assert "No attendance event is scheduled today." in client_b.get("/").text
    # If client_b's construction hijacked the global override, this would
    # now render the no-event page (client_b's DB) instead of Seed Event.
    assert "Seed Event" in client_a.get("/").text
    assert "No attendance event is scheduled today." in client_b.get("/").text
