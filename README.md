# Pricehawk

Pricehawk watches product pages and tells you on [Telegram](https://telegram.org/) when a product is back in stock or its price drops. You add products, and set what to be told about each, on its web page.

## How it works

1. On the web page, paste the address of a product page and press **Test**. Pricehawk reads the page and shows what it found: the product, its price, whether it's in stock and, when the page offers several variants (colour, size, storage…), each of them to choose from. A page it can't read says why.
2. Choose what to be told about: the product being back in stock, its price dropping to a target price or below, or any price drop. And how often to check it, unless the default suits.
3. Pricehawk checks each product as often as set, and tells you on Telegram what is worth telling, once:

   > 📉 **Price drop**<br>
   > Apple iPhone 18 Pro MAX 1 TB - preto<br>
   > Preto · 1 TB<br>
   > **€2,199.00** · was €2,337.00 · target €2,200.00
   >
   > amazon.es · pricehawk

4. Each product on the web page shows its price and stock as last read, a chart of its price over time, and when it is checked next, with **Check now**, **Edit**, **Pause** and **Delete**.

Also:

- **Exact variants:** a product is watched as the exact variant chosen, and every check makes sure the page still shows that one. If it shows another, as Amazon does for discontinued variants, the check fails rather than reading the price of the wrong one.
- **Failures** are told too: a product that can't be checked three times in a row, because the shop blocks pricehawk or changed its page, say. It is tried again after 15 and 30 minutes first, so a passing failure goes unnoticed. When a shop fails several products, a single message tells about all of them, and another once they can be checked again.
- **Politeness:** requests to the same shop are 5 seconds apart, and checks are spread over time, so shops don't take pricehawk for a bot.
- **Self-contained:** a single static binary, web page and SQLite database included, in a small distroless image that runs as non-root and checks its own health.

> [!IMPORTANT]
> The web page has no authentication: it is meant for your local network. To reach it away from home, connect through a VPN rather than exposing it to the internet.

## Shops

- **Amazon**, any of its stores (amazon.es, amazon.de, amazon.co.uk…). Only offers sold and shipped by Amazon count, never those of marketplace sellers, even when Amazon ships them. By default, only the Amazon of the store counts: Amazon.es on amazon.es. A product can also count Amazon's other stores, such as Amazon UK selling on amazon.es.
- **Shops that publish [schema.org](https://schema.org/Product) product data**, which many do for search engines: the [Ubiquiti Store](https://eu.store.ui.com/) and [Mauser](https://mauser.pt/), say. **Test** tells whether a shop does.

Pages that only show their price once JavaScript runs, or behind a bot protection pricehawk can't pass, can't be read.

## Getting started

### What you need

- A Telegram bot: [@BotFather](https://t.me/BotFather) creates it and gives you its token. To have the alerts in a group, add the bot to it; in a group with topics, they can go to one of them.

### Docker Compose

```yaml
services:
  pricehawk:
    image: rrvieir4/pricehawk:latest
    container_name: pricehawk
    restart: unless-stopped
    user: "1000:1000"
    ports:
      - "7879:7879"
    environment:
      - TZ=Europe/Lisbon
    volumes:
      - ./pricehawk:/data
    read_only: true
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
```

The `./pricehawk` folder must exist and be writable by the `user` set, which owns the database. Then open `http://<host>:7879/settings` and set up Telegram:

1. Enter the bot token.
2. Send the bot a message, or `/start` in the group or topic, and press **Find the chat**: pick the chat, or topic, the alerts go to.
3. **Send a test message**, and save.

Nothing is checked until Telegram is set up, since the alerts could not be sent.

### Configuration

The settings are set on the web page, and kept in the database. Only how pricehawk runs is set with environment variables:

| Variable        | Default        | What                                                  |
| --------------- | -------------- | ----------------------------------------------------- |
| `TZ`            | UTC            | The time zone of the times shown in the alerts.        |
| `DATABASE_PATH` | `pricehawk.db` | The SQLite database. The image sets `/data/pricehawk.db`. |
| `LOG_LEVEL`     | `info`         | `debug`, `info`, `warn` or `error`.                   |

## Development

It needs Go and Node. `make` lists the tasks:

```console
make run      # build and run at http://localhost:7879, configured by .env (see .env.example)
make dev      # the same, with a live-reloading UI at http://localhost:5173
make check    # the Go tests, go vet, gofmt, golangci-lint, and the UI's type check and lint
make image    # the Docker image, into the local Docker
```

`go test -tags integration ./internal/shop` reads products of each shop supported on the real sites, which tells when one of them changed its pages.

## License

[MIT](LICENSE)
