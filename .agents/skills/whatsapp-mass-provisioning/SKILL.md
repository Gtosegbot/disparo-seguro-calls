---
name: whatsapp-mass-provisioning
description: Provisionamento em massa de instâncias WhatsApp em Go (disparo-seguro-calls) no modo mobile headless (SMS/Call/OTP) e companion, com proxy dedicado (Geonix), integração 5Sim/HeroSMS e persistência no PostgreSQL, isolando BitBrowser/Kestra/ADB para redes sociais.
---

# Provisionamento WhatsApp Headless (Mobile + Companion)

## 1. Isolamento
- **Zero Emulação Visual no WhatsApp:** BitBrowser, GeeLark, Kestra e ADB ficam exclusivos para redes sociais (Instagram, TikTok, Meta Ads).
- **Motor 100% Go + PostgreSQL:** Criação, ativação, proxy e persistência ocorrem no `disparo-seguro-calls` salvando chaves por sessão no PostgreSQL (`wacalls_<id>`).

## 2. Modos de Conexão (`connection_mode` imutável)
- **`mobile` (números virgens/descartáveis 20 min):** Registro primário direto via `SMS`, `Call` ou `OTP` com proxy dedicado, persistindo chaves no PostgreSQL sem celular externo.
- **`companion` (dispositivo vinculado):** Pareamento via QR Code ou Paircode (`/pair-code`), obrigatório para chamadas VoIP WebSocket (`GET /calls/{id}/ws` em PCM16) e WebRTC (`pion`).
- **Estados:** `disconnected` -> `connecting` -> `connected`.

## 3. Fluxo Obrigatório de Ativação Mobile (5Sim / HeroSMS + Geonix)
1. **Trava de Proxy:** Vincular proxy individual Geonix (`POST /api/sessions/{sid}/proxy`) antes de qualquer compra de número ou handshake.
2. **Aquisição (20 min):** Solicitar número via `SmsProvider` (`5sim` ou `herosms`) lendo tokens apenas de variáveis de ambiente.
3. **Disparo & Erros:**
   - `HTTP 409` (`status: "sent"`): avançar para polling do OTP respeitando `retry_after`.
   - `blocked` / `too_many_guesses` / timeout: cancelar número no provedor para estorno e registrar falha no PostgreSQL.
4. **Verificação:** Submeter OTP (`POST /instance/mobile/verify-code`) e persistir sessão `connected`.
5. **Preservação DeskVoice:** Manter `GET /calls/{id}/ws` (PCM16), WebRTC `pion`, SIP e webhooks HMAC (`X-Webhook-Signature`).
