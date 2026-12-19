# Kartensitzungen bei 100 % SoC beenden

Die Funktion ist pro Wallbox **standardmäßig ausgeschaltet**. Sie greift nur bei Karten, die du im erweiterten Feld `stoponfull` der jeweiligen Wallbox eingetragen hast. Entferne alle Einträge, um sie wieder auszuschalten. Die bestehende OCPP-Verbindung zum Abrechnungsanbieter bleibt erhalten.

## Wann evcc den Stopp anfordert

1. Während die Karte autorisiert ist und das Fahrzeug lädt, muss evcc einen SoC größer als 0 und kleiner als 100 % empfangen.
2. Beim ersten direkt gemeldeten Wert von 100 % prüft evcc die Sitzung erneut. Der Stopp funktioniert auch, wenn der Stromfluss inzwischen aufgehört hat.
3. Der Stopp hat Vorrang vor Schnellladen, Ladeplan und Klimatisierung. Ein angezeigter, gerundeter oder von evcc hochgerechneter Wert allein löst ihn nicht aus.

Eine Ladepause, ein unteres Ladelimit oder 0 W lösen diese Funktion nicht aus. Nach einem Neustart reicht ein erster Wert von 100 % nicht aus. Die Messung unter 100 % schützt vor einem alten Wert aus der letzten Sitzung. Ein Fahrzeug, das nur 99 % meldet, wird durch diese Funktion nicht gestoppt.

## Efacec QC45 über Modbus TCP

**Nur CCS und CHAdeMO.** Voraussetzung ist die [QC45-Integration](https://github.com/BugUser0815/QC45/tree/main/native-integration) mit DC-SoC, Kartenkennung und aktivem RemoteStop bei ausdrücklichem Entzug der DC-Freigabe. Der Typ-2-Ausgang bleibt unter Kontrolle der Stationsfirmware.

Übernimm für jede eigene Karte die exakte Kennung aus der Ladepunktkonfiguration. Groß- und Kleinschreibung müssen übereinstimmen. Verwende keine gemeinsam genutzten Backend-Kennungen. Die folgenden Adressen und Kennungen sind Beispiele. Ergänze bei einer vorhandenen Wallbox nur das neue Feld.

```yaml
chargers:
  - name: dc
    type: template
    template: efacec-qc45
    modbus: tcpip
    host: 192.0.2.10
    port: 1502
    id: 1
    mode: dc
    stoponfull:
      - "DC-KARTE-01"
      - "DC-KARTE-02"
```

evcc prüft die DC-Sitzung, die Karte, die Zählerstände, den Anschluss und den SoC in einem gemeinsamen Modbus-Lesevorgang. Bei 100 % entzieht es die DC-Freigabe über Register 110. Die Bridge fordert den nativen Sitzungsstopp an. Während die Sitzung schließt, verhindert evcc eine erneute Freigabe. Bleibt die Sitzung nach 30 Sekunden noch aktiv, erscheint ein Fehler im Protokoll.

## KEBA KeContact P30 x mit Modbus TCP und direktem OCPP

Die Leistungsregelung bleibt auf Modbus TCP. Register 5014 kann die Ladung pausieren. Für die Abmeldung der Karte nutzt evcc zusätzlich die lokale **KEBA-UDP-Schnittstelle auf Port 7090**. Die UDP-Funktion der Wallbox muss aktiv sein. Die Station muss Antworten an UDP 7090 des evcc-Rechners senden können. Bei Docker die Portfreigabe bzw. das Host-Netzwerk prüfen. UDP nur im vertrauenswürdigen Ladenetz verwenden.

Für die KEBA werden zwei Werte benötigt.

| Eintrag | Wert | Beispiel |
| --- | --- | --- |
| RFID-Identifikation am Fahrzeug in evcc | Die acht Hex-Zeichen, die evcc über Modbus für diese Karte anzeigt | `00112233` |
| `stoponfull` an der Wallbox | Der vollständige RFID-Tag aus KEBA-UDP `report 100` mit 16 Hex-Zeichen | `0011223344556600` |

Verknüpfe die kurze Kennung mit genau einem Fahrzeug, das einen SoC liefert. Eine allgemeine Gastzuordnung oder ein Platzhalter reicht nicht. Die ersten acht Zeichen der vollständigen Kennung müssen zur angezeigten Modbus-Kennung passen. Die vollständige Kennung immer auslesen, fehlende Stellen nie raten. Kennungen nur lokal speichern.

```yaml
chargers:
  - name: ac
    type: template
    template: keba-modbus
    modbus: tcpip
    host: 192.0.2.20
    port: 502
    id: 255
    stoponfull:
      - "0011223344556600"
```

### Vollständige Kennung auslesen

Starte mit deiner eigenen Karte eine Sitzung. Auf einem Rechner im Ladenetz mit freiem UDP-Port 7090 kannst du mit Python 3 den aktuellen Bericht abfragen. Ersetze die Beispieladresse durch die IP der eigenen KEBA. Die Abfrage liest ausschließlich den Bericht.

```python
import json
import socket

with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
    sock.settimeout(3)
    sock.bind(("", 7090))
    sock.connect(("192.0.2.20", 7090))
    sock.send(b"report 100")
    report = json.loads(sock.recv(2048))
    if (str(report.get("ID")) == "100" and report.get("Session ID", 0) > 0
            and report.get("reason") == 0 and report.get("ended[s]") == 0):
        print(report["RFID tag"])
    else:
        print("Keine aktive Sitzung erkannt")
```

evcc prüft zusätzlich die Seriennummer der Station, die Sitzungsnummer, die Startzeit und die abgegebene Energie. Bei Übereinstimmung sendet evcc `stop` mit dem vollständigen Tag der aktiven Sitzung. Es prüft das lokale Ergebnis erneut über `report 100`. Bei ausbleibender Bestätigung sind höchstens drei Stoppanforderungen für die geprüfte Sitzung vorgesehen.

Der Fahrzeugdienst bestimmt die Aktualität des AC-SoC. Im normalen Abfragemodus `charging` fragt evcc bei einer erkannten Sitzung ab 90 % nach Ende des Stromflusses bis zu 15 Minuten lang höchstens einmal pro Minute zusätzlich nach. Ein vorhandener API-Cache bleibt wirksam. Die Modi `connected` und `always` verwenden weiterhin ihr eingestelltes Intervall.

## Praxistest vor dem regulären Einsatz

- Prüfe jede Station zuerst mit einer eigenen freigegebenen Karte. Beginne unterhalb von 100 % und kontrolliere, ob evcc Fahrzeug und SoC richtig erkennt.
- Vergleiche bei 100 % die Stoppanforderung im evcc-Protokoll, das lokale Sitzungsende und die vom Backend bestätigte OCPP-Nachricht `StopTransaction`. Prüfe, ob die Anbieter-App die Sitzung schon bei angestecktem Kabel als beendet ausweist. Bleibt sie offen, beende sie regulär mit Karte oder App und stecke ab.
- Prüfe die Endzeit auf dem Ladebeleg und die Tarifbedingungen für jede Ladekarte. Zeitgebühren können bereits während des Ladens entstehen oder von der Anschlussdauer abhängen. Die Meldung „lokal beendet“ allein bestätigt keine Gebührenfreiheit.
- Kontrolliere mit einer zweiten, nicht eingetragenen eigenen Karte, dass kein automatischer Sitzungsstopp ausgelöst wird. Gib einen öffentlich nutzbaren Stellplatz nach dem Laden frei.

## Technische Unterlagen

- [KEBA P30 UDP Programmers Guide, Abschnitte 3.2.5 und 3.2.10](https://manuals.plus/m/5a9cba8d3a1fe3dc62fc0bcfdd2b42bc7d6605dab92a9e1dfab2891582430071)
- [KEBA P30 Modbus TCP Programmers Guide, Register 1500 und 5014](https://manuals.plus/m/b54ff1dd2036d69b28cf418eb2e640c67c449af97c35e07a0e5f852b10d7f686)
- [evcc-Fahrzeugerkennung per RFID](https://docs.evcc.io/de/features/vehicle/)
