# Test-only SSH+SFTP server standing in for the NAS (no sshd available in CI sandbox).
import asyncio, asyncssh, sys, subprocess

async def handle(proc):
    cmd = proc.command
    if cmd:
        r = subprocess.run(['bash', '-c', cmd], capture_output=True, text=True)
        proc.stdout.write(r.stdout); proc.stderr.write(r.stderr); proc.exit(r.returncode); return
    proc.stdout.write('NAS-SHELL> ')
    try:
        async for line in proc.stdin:
            proc.stdout.write('got:' + line.strip() + '\r\nNAS-SHELL> ')
    except asyncssh.BreakReceived:
        pass
    proc.exit(0)

class S(asyncssh.SSHServer):
    def password_auth_supported(self): return True
    def begin_auth(self, u): return True
    def validate_password(self, u, p): return u == 'admin' and p == 'secret'

async def main(port):
    key = asyncssh.generate_private_key('ssh-ed25519')
    await asyncssh.listen('127.0.0.1', port, server_factory=S, server_host_keys=[key],
        process_factory=handle, sftp_factory=True, allow_scp=False)
    print('ready', flush=True)
    await asyncio.Event().wait()

asyncio.run(main(int(sys.argv[1])))
