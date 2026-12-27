#!/usr/bin/env python3
"""Writes the made-up CSV files next to this script (every person is invented). Run again after changing it:
python3 -I tests/csv/make.py"""
import os

D = os.path.dirname(os.path.abspath(__file__))


def put(name, data):
    with open(os.path.join(D, name), "wb") as f:
        f.write(data)


ENTRA_HEAD = "userPrincipalName,displayName,surname,mail,givenName,userType,accountEnabled"
entra = [
    "kari@example.org,Kari Example,Example,kari@example.org,Kari,Member,True",
    "ola@tenant.example.org,Ola Example,Example,ola.example@example.org,Ola,Member,True",
    "per_example.com#EXT#@tenant.onmicrosoft.com,Per Guest,Guest,per@example.com,Per,Guest,True",
    "nina_van_dyk_example.net#EXT#@tenant.onmicrosoft.com,Nina Guest,Guest,,Nina,Guest,True",
    "gone@example.org,Gone Person,Person,gone@example.org,Gone,Member,False",
    "KARI@example.org,KARI EXAMPLE,Example,,Kari,Member,True",
    ",Meeting room 3,,,,Member,True",
]
put("entra.csv", ("\r\n".join([ENTRA_HEAD] + entra) + "\r\n").encode("utf-8-sig"))
put("admincenter.csv", "User principal name,Display name,Block credential\nbo@example.org,Bo Example,False\nblocked@example.org,Blocked Example,True\n".encode())
put("semicolon.csv", "Navn;E-mail Address;Name\nx;ase@example.org;Åse Ødegård\ny;bjorn@example.org;Bjørn Æsen\n".encode())
put("sep.csv", "sep=;\nmail;displayName\nsep@example.org;Sep, Example; \n".encode())
put("tab.csv", "mail\tdisplayName\ntab@example.org\tTab Example\n".encode())
put("utf8-bom.csv", "mail,displayName\nbom@example.org,Bøm Åse\n".encode("utf-8-sig"))
text = "mail\tdisplayName\nwide@example.org\tØystein Wåge\n"
put("utf16le.csv", b"\xff\xfe" + text.encode("utf-16-le"))
put("utf16be.csv", b"\xfe\xff" + text.encode("utf-16-be"))
put("utf16le-nobom.csv", text.encode("utf-16-le"))
put("windows1252.csv", "mail;displayName\nlatin@example.org;Jørgen Blåbærsyltetøy\n".encode("cp1252"))
put("quotes.csv", b'mail,displayName\r\n"q1@example.org","Example, Quoted ""Q"""\r\n"q2@example.org","Two\r\nlines"\r\nq3@example.org,After\r\n\r\n')
put("template.csv", b"version:v1.0\nUser name [userPrincipalName] Required,Name [displayName] Required,Block sign in (Yes/No) [accountEnabled] Required\ntpl@example.org,Template Example,Yes\n")
put("group-members.csv", b"version:v1.0\nid,userPrincipalName,displayName,objectType,userType\n1,member@example.org,Member Example,User,Member\n")
put("membertype.csv", b"email,name,MemberType\nhuman@example.org,Human Example,User\nroom@example.org,Room,Device\n")
put("no-columns.csv", b"Kontakt,Avdeling\nmystery@example.org,Lager\nother@example.org,Butikk\n")
put("two-email-columns.csv", b"mail,Mail,name\nfirst@example.org,second@example.org,Two Columns\n")
put("plain-list.csv", b"one@example.org\ntwo@example.org\n\nnot an address\n")
put("hostile.csv", "mail,displayName\nevil@example.org,\"=HYPERLINK(\"\"http://example.org\"\")\"\nhtml@example.org,<img src=x onerror=alert(1)>\nlong@example.org," .encode() + "x" .encode() * 300 + "\nrtl@example.org,abc\u202egpj.exe\n\"<script>@example.org\",Script\n".encode())
put("empty.csv", b"")
put("header-only.csv", b"mail,displayName\n")
put("open-quote.csv", b'mail,displayName\na@example.org,"never closed\nb@example.org,B\n')
# the first bytes of a PNG and of a zip (an .xlsx)
put("picture.csv", bytes([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0x0D, 0x49, 0x48, 0x44, 0x52, 0, 0, 1, 0]) + bytes(range(256)))
put("workbook.csv", b"PK\x03\x04" + bytes(40))
