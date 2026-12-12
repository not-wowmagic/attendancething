"""Characterization: GET /health and the captive-portal probes."""
import pytest


def test_health_ok_offline_shape(http_client):
    response = http_client.get("/health")
    assert response.status_code == 200
    body = response.json()
    assert body["status"] == "ok"
    assert body["offline"] is True
    assert "time" in body and body["time"]


@pytest.mark.parametrize("path", [
    "/generate_204", "/gen_204", "/hotspot-detect.html",
    "/ncsi.txt", "/connecttest.txt",
])
def test_captive_probes_redirect_to_root(http_client, path):
    response = http_client.get(path, follow_redirects=False)
    assert response.status_code == 302
    assert response.headers["location"] == "/"


def test_health_has_no_auth(http_client):
    # No cookies at all: /health must still answer (used by load_check/smoke).
    response = http_client.get("/health")
    assert response.status_code == 200
