# KEBA P30 nach vier Stunden abmelden

Die Option `stopafter4h` gilt pro KEBA P30. Sie erfasst jede Sitzung, auch bei Gästen, ohne Fahrzeugzuordnung und ohne SoC. Pausen zählen mit. Die Regel beendet keine Sitzung allein wegen eines vollen Akkus. Reguläre Stopps durch das Fahrzeug, den Benutzer oder die Station bleiben möglich.

## Einrichtung

Bei einer bestehenden Wallbox mit dem Template `keba-modbus` den Eintrag `stopafter4h: true` ergänzen oder die erweiterte Einstellung in evcc einschalten. Ohne diese Einstellung bleibt das Verhalten unverändert. Die folgende Adresse ist ein Beispiel.

```yaml
chargers:
  - name: ac
    type: template
    template: keba-modbus
    modbus: tcpip
    host: 192.0.2.20
    port: 502
    id: 255
    stopafter4h: true
```

- Modbus TCP regelt weiterhin die Leistung. Die direkte OCPP-Verbindung zum Anbieter bleibt bestehen.
- Die P30 muss zusätzlich UDP auf Port 7090 unterstützen. Die Wallbox muss direkt erreichbar sein und an denselben Port des evcc-Rechners antworten können. Bei Containern die UDP-Portfreigabe prüfen. Die Schnittstelle nur in einem vertrauenswürdigen lokalen Netz verwenden.
- Für die Abmeldung muss die Autorisierung der P30 aktiv sein. Die für den Start verwendete Karte muss der Station als vollständige RFID-Kennung vorliegen. In evcc werden keine Kartenlisten benötigt.

## Was nach vier Stunden passiert

evcc liest über `report 100` die Sitzungsnummer und den Startzeitpunkt der Wallbox. Bei synchronisierten Zeitstempeln müssen die Uhren der Wallbox und des evcc-Rechners stimmen. Die Frist übersteht einen evcc-Neustart, solange die P30 die laufende Sitzung meldet. Bei einem Neustart der P30 kann deren Sitzungsbericht verloren gehen.

Im ersten Regelzyklus ab 14.400 Sekunden sendet evcc den Abmeldebefehl `stop` mit der aktuellen Kennung und sperrt die Ladefreigabe. Die Seriennummer im Bericht muss zur Modbus-Station passen. Ein weiterer Bericht prüft das lokale Ende. evcc sendet höchstens drei Abmeldeversuche pro Sitzung und Programmlauf. Eine neue Sitzung erhält eine eigene Frist.

Fehlt die vollständige RFID-Kennung, kann evcc die Stromabgabe per Modbus unterbrechen. Die Abrechnung kann dabei weiterlaufen. Fehlt der Sitzungsbericht oder ist die Zeit unplausibel, protokolliert evcc den Fehler. Ohne belastbare Zeit ist kein automatischer Vier-Stunden-Stopp möglich.

## Prüfung vor dem Einsatz

Mit einer repräsentativen Karte eine Sitzung inklusive Ladepause testen. Im Abrechnungsbackend die Endzeit, den Zählerstand und den Umgang mit weiterhin eingestecktem Kabel prüfen. Dabei den zeitlichen Versatz durch das evcc-Regelintervall berücksichtigen. Vor einer neuen Sitzung prüfen, dass der nächste Gast wieder laden kann.

Für die QC45 ist die Vier-Stunden-Regel direkt in der stationsseitigen OCPP-Bridge vorgesehen. Der Modbus-Treiber der QC45 bleibt unverändert.
