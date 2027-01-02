package comments

/* want `needs a reason` */ //invariant:allow strictwrites
/* want `no invariant rule is called nothing` */ //invariant:allow nothing -- because
/* want `write //invariant:allow` */ //invariant:ignore
//invariant:allow layering -- a good reason

func f() {}
