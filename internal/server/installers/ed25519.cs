using System;
using System.IO;
using System.Numerics;
using System.Security.Cryptography;

// Ed25519 signature check (RFC 8032, section 5.1.7) for Windows PowerShell,
// which has no built-in Ed25519. It only verifies; it never signs. Plain C# 5
// so the compiler that ships with Windows PowerShell 5.1 accepts it.
public static class HarborEd25519
{
    static readonly BigInteger P = BigInteger.Pow(2, 255) - 19;
    static readonly BigInteger L = BigInteger.Pow(2, 252) + BigInteger.Parse("27742317777372353535851937790883648493");
    static readonly BigInteger D = Mod(-121665 * Inv(121666));
    static readonly BigInteger D2 = Mod(2 * D);

    struct Point
    {
        public BigInteger X, Y, Z, T;
    }

    static BigInteger Mod(BigInteger a)
    {
        BigInteger r = BigInteger.Remainder(a, P);
        return r.Sign < 0 ? r + P : r;
    }

    static BigInteger Inv(BigInteger a)
    {
        return BigInteger.ModPow(Mod(a), P - 2, P);
    }

    static Point Identity()
    {
        Point q;
        q.X = 0; q.Y = 1; q.Z = 1; q.T = 0;
        return q;
    }

    static Point Add(Point p, Point q)
    {
        BigInteger a = Mod((p.Y - p.X) * (q.Y - q.X));
        BigInteger b = Mod((p.Y + p.X) * (q.Y + q.X));
        BigInteger c = Mod(Mod(p.T * D2) * q.T);
        BigInteger d = Mod(2 * p.Z * q.Z);
        BigInteger e = b - a, f = d - c, g = d + c, h = b + a;
        Point r;
        r.X = Mod(e * f); r.Y = Mod(g * h); r.T = Mod(e * h); r.Z = Mod(f * g);
        return r;
    }

    static Point Multiply(BigInteger k, Point p)
    {
        Point acc = Identity();
        while (k.Sign > 0)
        {
            if (!k.IsEven) acc = Add(acc, p);
            p = Add(p, p);
            k >>= 1;
        }
        return acc;
    }

    static bool Equal(Point p, Point q)
    {
        return Mod(p.X * q.Z - q.X * p.Z).IsZero && Mod(p.Y * q.Z - q.Y * p.Z).IsZero;
    }

    static BigInteger LittleEndian(byte[] b, int offset, int count)
    {
        byte[] t = new byte[count + 1];
        Array.Copy(b, offset, t, 0, count);
        return new BigInteger(t);
    }

    static bool Decode(byte[] b, int offset, out Point point)
    {
        point = Identity();
        BigInteger v = LittleEndian(b, offset, 32);
        int sign = (b[offset + 31] & 0x80) != 0 ? 1 : 0;
        BigInteger y = v & (BigInteger.Pow(2, 255) - 1);
        if (y >= P) return false;
        BigInteger yy = Mod(y * y);
        BigInteger u = Mod(yy - 1), w = Mod(D * yy + 1);
        BigInteger x2 = Mod(u * Inv(w));
        BigInteger x = BigInteger.ModPow(x2, (P + 3) / 8, P);
        if (!Mod(x * x - x2).IsZero) x = Mod(x * BigInteger.ModPow(2, (P - 1) / 4, P));
        if (!Mod(x * x - x2).IsZero) return false;
        if (x.IsZero && sign == 1) return false;
        if ((x.IsEven ? 0 : 1) != sign) x = P - x;
        point.X = x; point.Y = y; point.Z = 1; point.T = Mod(x * y);
        return true;
    }

    // Verify reports whether signatureHex (128 hex characters) is a valid
    // signature by publicKeyHex (64 hex characters) over the bytes of the file.
    public static bool Verify(string publicKeyHex, string signatureHex, string path)
    {
        byte[] pub = FromHex(publicKeyHex, 32);
        byte[] sig = FromHex(signatureHex, 64);
        if (pub == null || sig == null) return false;
        BigInteger s = LittleEndian(sig, 32, 32);
        if (s >= L) return false;
        Point a, r;
        if (!Decode(pub, 0, out a) || !Decode(sig, 0, out r)) return false;

        byte[] digest;
        using (SHA512 sha = SHA512.Create())
        using (FileStream f = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read))
        {
            sha.TransformBlock(sig, 0, 32, null, 0);
            sha.TransformBlock(pub, 0, 32, null, 0);
            byte[] buf = new byte[1 << 16];
            int n;
            while ((n = f.Read(buf, 0, buf.Length)) > 0) sha.TransformBlock(buf, 0, n, null, 0);
            sha.TransformFinalBlock(new byte[0], 0, 0);
            digest = sha.Hash;
        }
        BigInteger k = LittleEndian(digest, 0, 64) % L;

        Point b;
        Decode(FromHex("5866666666666666666666666666666666666666666666666666666666666666", 32), 0, out b);
        return Equal(Multiply(s, b), Add(r, Multiply(k, a)));
    }

    static byte[] FromHex(string hex, int length)
    {
        if (hex == null || hex.Length != 2 * length) return null;
        byte[] r = new byte[length];
        for (int i = 0; i < length; i++)
        {
            int hi = Nibble(hex[2 * i]), lo = Nibble(hex[2 * i + 1]);
            if (hi < 0 || lo < 0) return null;
            r[i] = (byte)(hi * 16 + lo);
        }
        return r;
    }

    static int Nibble(char c)
    {
        if (c >= '0' && c <= '9') return c - '0';
        if (c >= 'a' && c <= 'f') return c - 'a' + 10;
        if (c >= 'A' && c <= 'F') return c - 'A' + 10;
        return -1;
    }
}
