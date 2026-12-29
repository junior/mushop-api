# Security

## Report a problem

Use "Report a vulnerability" on the Security page of this repository. Only the maintainers can read
such a report. Please do not open a public issue for it.

The newest version gets the fixes.

## What it is made for

MuShop is a demo. Everybody who can open it can register, and everybody can use the sample customer.
So do not put real people's data into it, and tell your visitors not to do it.

If you run it where others can reach it:

- Put it behind something that speaks https, and set `MUSHOP_PUBLIC_URL` to that address. The cookie is
  then sent over https only.
- Limit there how often one visitor can call. The shop does not do it, and somebody who sends thousands of
  calls pushes the carts and accounts of others out of the sample data.
- Keep port 8081 to yourself. It has the health and the numbers of the program.
- Keep the services behind the shop to yourself, and the agent and its door, too. They believe whoever calls
  them.
- Give `MUSHOP_SECRET` a random value, and keep it out of your repository.
- Keep the key of a language model out of the shop, which has no setting for it, and out of your agent, which
  reads what strangers write. [The example](examples/agent/README.md#no-key-for-the-agent) keeps it in a small
  program of its own, the door to the model.
- Set a spending limit where you get your model. `MUSHOP_HELPER_RUNS` limits the questions a day, but
  not what an answer costs.
