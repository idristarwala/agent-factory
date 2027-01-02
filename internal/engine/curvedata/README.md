# Learning-curve series

Daily totals built from two public datasets. Both are licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

| File | Source | What one row is |
| --- | --- | --- |
| `online-retail.csv` | Daqing Chen, [Online Retail](https://archive.ics.uci.edu/dataset/352/online+retail), UCI Machine Learning Repository, 2015, `10.24432/C5BW33` | Units sold that day, without cancelled invoices and negative quantities. A day with no invoices is 0. The last day of the source covers only part of a day and is left out. |
| `household-power.csv` | Georges Hebrail and Alice Berard, [Individual Household Electric Power Consumption](https://archive.ics.uci.edu/dataset/235/individual+household+electric+power+consumption), UCI Machine Learning Repository, 2006, `10.24432/C58K54` | Kilowatt hours used that day by one household. A day with fewer than 1,200 of its 1,440 minutes is blank, and the replay fills it with the same weekday one week earlier. |

The changes made to the sources are the daily totals and the rules in the table.
