from fastapi.testclient import TestClient

from app.main import app


with TestClient(app) as client:
    response = client.get("/")
    assert response.status_code == 200
    html = response.text
    assert 'name="first_name"' in html
    assert 'name="last_name"' in html
    assert 'name="section"' in html
    assert "student_number" not in html
    assert 'name="pin"' not in html
    assert 'name="event_code"' not in html
    assert html.count('<option value="1-') == 15
print("student_form_ok sections=15 legacy_fields=0")
