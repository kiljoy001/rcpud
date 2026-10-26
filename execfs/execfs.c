/*
 * execfs - remote execution service for rcpud.
 *
 * rcpud stages a Plan 9 executable into this machine's namespace and asks
 * execfs to run it, so binaries that only 9front can execute behave like
 * ordinary commands typed in a Linux shell.
 *
 * The protocol is the Plan 9 clone-file idiom. Every open of /srv/exec/clone
 * is one execution, so concurrent callers never share state:
 *
 *	fd := open("/srv/exec/clone", ORDWR)
 *	write(fd, "/tmp/.p9exec/<sha>\000argv0\000arg1\000...\n")
 *	read(fd, buf)   -> "exit 0\n" | "signal interrupt\n" | "fail ...\n"
 *
 * The write is line-terminated so a 9P write split across messages is
 * harmless. The read blocks until the child exits. Arguments may not contain
 * newlines.
 *
 * Build on 9front:
 *	6c execfs.c && 6l -o execfs execfs.6
 *	execfs -s exec &          # serves /srv/exec
 *
 * Build a portable copy for testing on Linux with plan9port:
 *	make execfs
 *
 * execfs is started at login (or from the session script) and inherits the
 * user's namespace, so routed programs share /dev/cons, /dev/draw and the
 * clipboard with the rest of the session.
 */

#include <u.h>
#include <libc.h>
#include <fcall.h>
#include <thread.h>
#include <9p.h>

enum {
	Maxreq = 16 * 1024,
	Maxargv = 64,
	Maxstatus = 128,
};

typedef struct Run Run;
struct Run {
	char	req[Maxreq];
	int	nreq;
	int	started;
	int	pid;
	char	status[Maxstatus];
};

static Srv fs;

static int
numeric(char *s)
{
	if(*s == 0)
		return 0;
	for(; *s; s++)
		if(*s < '0' || *s > '9')
			return 0;
	return 1;
}

/* splitreq turns the request buffer into path + argv. */
static int
splitreq(Run *run, char **path, char **argv)
{
	char *p, *end, *nl;
	int nf, i;

	nf = 0;
	nl = memchr(run->req, '\n', run->nreq);
	if(nl != nil)
		*nl = 0;
	end = nl ? nl : run->req + run->nreq;
	for(p = run->req; p < end; p += strlen(p) + 1) {
		if(nf >= Maxargv)
			return -1;
		argv[nf++] = p;
	}
	if(nf == 0 || argv[0][0] == 0)
		return -1;

	/* The first field is the staged path; the rest is argv. */
	*path = argv[0];
	if(nf == 1) {
		argv[0] = *path;
		return 1;
	}
	for(i = 1; i < nf; i++)
		argv[i - 1] = argv[i];
	argv[nf - 1] = nil;
	return nf - 1;
}

static void
startrun(Run *run)
{
	char *path, *argv[Maxargv];
	int n;

	memset(argv, 0, sizeof argv);
	n = splitreq(run, &path, argv);
	if(n < 0) {
		snprint(run->status, sizeof run->status, "fail malformed request\n");
		run->started = 1;
		return;
	}

	if(access(path, AEXIST) < 0) {
		snprint(run->status, sizeof run->status, "fail %s: %r\n", path);
		run->started = 1;
		return;
	}

	if(chatty9p) {
		int i;
		fprint(2, "execfs: n=%d path=[%s]", n, path);
		for(i = 0; i < n; i++)
			fprint(2, " argv[%d]=[%s]", i, argv[i]);
		fprint(2, "\n");
	}

	switch(run->pid = rfork(RFPROC | RFFDG)) {
	case -1:
		snprint(run->status, sizeof run->status, "fail rfork: %r\n");
		run->started = 1;
		return;
	case 0:
		exec(path, argv);
		sysfatal("exec %s: %r", path);
	}
	run->started = 1;
}

/*
 * waitpidfor returns the Waitmsg for one child.
 *
 * plan9port has waitfor(pid). 9front does not, but its lib9p forks a process
 * per request, so a plain wait() in this process only ever sees our own child.
 */
static Waitmsg*
waitpidfor(int pid)
{
#ifdef EXECFS_PORTABLE
	return waitfor(pid);
#else
	Waitmsg *w;

	for(;;) {
		w = wait();
		if(w == nil || w->pid == pid)
			return w;
		free(w);
	}
#endif
}

static void
waitrun(Run *run)
{
	Waitmsg *w;
	int code;

	if(!run->started) {
		snprint(run->status, sizeof run->status, "fail no request\n");
		return;
	}
	if(run->status[0] != 0)
		return;
	if(run->pid <= 0) {
		snprint(run->status, sizeof run->status, "fail not started\n");
		return;
	}

	/*
	 * waitfor, not wait: concurrent request threads may be waiting for
	 * different children, and a shared reap would steal statuses.
	 */
	w = waitpidfor(run->pid);
	if(w == nil) {
		snprint(run->status, sizeof run->status, "fail wait: %r\n");
		return;
	}
	if(w->msg[0] == 0) {
		/* plan9port reports a clean exit with an empty status. */
		snprint(run->status, sizeof run->status, "exit 0\n");
	} else if(numeric(w->msg)) {
		code = atoi(w->msg);
		snprint(run->status, sizeof run->status, "exit %d\n", code);
	} else if(strncmp(w->msg, "signal: ", 8) == 0)
		snprint(run->status, sizeof run->status, "signal %s\n", w->msg + 8);
	else
		snprint(run->status, sizeof run->status, "fail %s\n", w->msg);
	free(w);
}

static void
fsopen(Req *r)
{
	Run *run;

	run = emalloc9p(sizeof *run);
	r->fid->aux = run;
	respond(r, nil);
}

static void
fsread(Req *r)
{
	Run *run;

	run = r->fid->aux;
	if(run == nil) {
		respond(r, "bad fid");
		return;
	}
	waitrun(run);
	if(chatty9p)
		fprint(2, "execfs: status [%s] offset %lld count %ld\n", run->status, r->ifcall.offset, r->ifcall.count);
	readstr(r, run->status);
	respond(r, nil);
}

static void
fswrite(Req *r)
{
	Run *run;
	long n;

	run = r->fid->aux;
	if(run == nil) {
		respond(r, "bad fid");
		return;
	}
	if(run->started) {
		respond(r, "already started");
		return;
	}
	n = r->ifcall.count;
	if(run->nreq + n >= sizeof run->req) {
		respond(r, "request too long");
		return;
	}
	memmove(run->req + run->nreq, r->ifcall.data, n);
	run->nreq += n;
	r->ofcall.count = n;

	if(memchr(run->req, '\n', run->nreq) == nil) {
		respond(r, nil);
		return;
	}
	startrun(run);
	respond(r, nil);
}

static void
fsdestroyfid(Fid *f)
{
	Run *run;

	run = f->aux;
	if(run == nil)
		return;
	f->aux = nil;
	free(run);
}

/*
 * libthread asks this before it lets threadmain return while other threads
 * are still running. With plan9port, threadpostmountsrv returns after starting
 * the server in another proc, so main is allowed to exit.
 */
int
threadmaybackground(void)
{
	return 1;
}

static void
usage(void)
{
	fprint(2, "usage: execfs [-D] [-s srvname] [-m mtpt]\n");
	threadexits("usage");
}

void
threadmain(int argc, char **argv)
{
	char *srvname, *mtpt;

	srvname = "exec";
	mtpt = nil;

	ARGBEGIN {
	case 'D':
		chatty9p++;
		break;
	case 's':
		srvname = EARGF(usage());
		break;
	case 'm':
		mtpt = EARGF(usage());
		break;
	default:
		usage();
	} ARGEND;

	if(argc != 0)
		usage();

	fs.open = fsopen;
	fs.read = fsread;
	fs.write = fswrite;
	fs.destroyfid = fsdestroyfid;
	fs.tree = alloctree(nil, nil, DMDIR | 0777, nil);
	createfile(fs.tree->root, "clone", nil, 0666, nil);

	/*
	 * On 9front this posts /srv/<srvname> and serves until killed. Under
	 * plan9port it creates a unix socket in $NAMESPACE and returns, so main
	 * has to be allowed to exit while the serve thread keeps running.
	 */
	/* 9front serves inside this call; plan9port returns and needs the exit. */
	threadpostmountsrv(&fs, srvname, mtpt, MREPL | MCREATE);
	threadexits(0);
}
